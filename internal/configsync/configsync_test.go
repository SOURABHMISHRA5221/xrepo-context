package configsync

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// TestTopLevelStringsStopsAtFirstSection mirrors the real TOML layout: the service
// URLs sit above the first [section], and section-scoped keys must not leak in.
func TestTopLevelStringsStopsAtFirstSection(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "production.toml", `
# a comment
CatalogServiceURL = "http://10.0.0.10/"
IdentityServiceURL = "http://10.0.0.70/"
KafkaBrokerList = ["10.0.0.60:9092"]
AutoGenNewsCards = 2

[ReadMoreText]
CatalogServiceURL = "http://should-not-win/"
Label = "read more"
`)

	got, err := TopLevelStrings(path)
	if err != nil {
		t.Fatalf("TopLevelStrings: %v", err)
	}

	if want := "http://10.0.0.10/"; got["CatalogServiceURL"] != want {
		t.Errorf("CatalogServiceURL = %q, want %q", got["CatalogServiceURL"], want)
	}
	if _, present := got["Label"]; present {
		t.Error("a key from inside a [section] leaked into the top-level values")
	}
	if _, present := got["KafkaBrokerList"]; present {
		t.Error("an array value should not be read as a string")
	}
	if _, present := got["AutoGenNewsCards"]; present {
		t.Error("a numeric value should not be read as a string")
	}
}

func TestServiceURLValues(t *testing.T) {
	in := map[string]string{
		"CatalogServiceURL":  "http://10.0.0.10/",
		"IdentityServiceURL": "http://10.0.0.70/",
		"KafkaServiceGroup":  "orders-prod",    // not a URL key
		"MetricsServer":      "10.0.0.90:9100", // no scheme
		"SomeOtherUrl":       "not-a-url",      // suffix matches, value does not
	}

	got := ServiceURLValues(in, "config.Config.")

	if len(got) != 2 {
		t.Fatalf("expected 2 service URLs, got %d: %v", len(got), got)
	}
	if want := "http://10.0.0.10/"; got["config.Config.CatalogServiceURL"] != want {
		t.Errorf("CatalogServiceURL = %q, want %q", got["config.Config.CatalogServiceURL"], want)
	}
}

// TestBaseURLsFromK8s reproduces the real manifests' shape, including a Service
// that exposes both REST and gRPC ports.
func TestBaseURLsFromK8s(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "service.yml", `
apiVersion: v1
kind: Service
metadata:
  name: orders-service-production
  namespace: production
spec:
  type: NodePort
  ports:
    - name: read-rest
      port: 8080
    - name: read-grpc
      port: 8081
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: orders-service-production
`)

	got, err := BaseURLsFromK8s(dir, "fallback-ns")
	if err != nil {
		t.Fatalf("BaseURLsFromK8s: %v", err)
	}

	want := "http://orders-service-production.production.svc.cluster.local:8080/"
	if len(got) != 1 || got[0] != want {
		t.Errorf("base URLs = %v, want exactly [%s]", got, want)
	}
}

func TestBaseURLsUsesNamespaceFallback(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "service.yml", `
kind: Service
metadata:
  name: svc-without-namespace
spec:
  ports:
    - name: rest
      port: 8080
`)

	got, err := BaseURLsFromK8s(dir, "production")
	if err != nil {
		t.Fatalf("BaseURLsFromK8s: %v", err)
	}
	want := "http://svc-without-namespace.production.svc.cluster.local:8080/"
	if len(got) != 1 || got[0] != want {
		t.Errorf("base URLs = %v, want [%s]", got, want)
	}
}

// TestDerivePreservesHandMaintainedAliases is the property that makes regeneration
// safe: catalog-service is reached at an internal IP that no manifest declares, and
// losing it would silently stop resolving the workspace's central edge.
func TestDerivePreservesHandMaintainedAliases(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "config/production.toml", "OrdersServiceURL = \"http://read.internal:8080/\"\n")

	k8sDir := t.TempDir()
	writeFile(t, k8sDir, "service.yml", `
kind: Service
metadata:
  name: catalog-service-production
  namespace: production
spec:
  ports:
    - name: card-rest
      port: 8080
`)

	existing := manifest.ConfigMap{
		Repo:          "catalog-service",
		ExtraBaseURLs: []string{"http://10.0.0.10/", "https://catalog.example.com/"},
	}

	got, err := Derive(Sources{
		Repo:         "catalog-service",
		ConfigFile:   "config/production.toml",
		RepoRoot:     repoRoot,
		K8sManifests: k8sDir,
		Namespace:    "production",
	}, existing)
	if err != nil {
		t.Fatalf("Derive: %v", err)
	}

	if len(got.ExtraBaseURLs) != 2 {
		t.Errorf("hand-maintained aliases were dropped: %v", got.ExtraBaseURLs)
	}
	if len(got.BaseURLs) != 1 {
		t.Errorf("derived base URLs = %v, want 1", got.BaseURLs)
	}
	// Both sets must be visible to the matcher, not just the derived ones.
	if len(got.AllBaseURLs()) != 3 {
		t.Errorf("AllBaseURLs = %v, want 3 entries", got.AllBaseURLs())
	}
	if got.Values["config.Config.OrdersServiceURL"] != "http://read.internal:8080/" {
		t.Errorf("values = %v", got.Values)
	}
}

// TestDeriveRefusesARepoWithNoAddress: a repo nothing can address is a silent hole
// in the graph, so it must fail loudly at generation time.
func TestDeriveRefusesARepoWithNoAddress(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, repoRoot, "config/production.toml", "SomeKey = \"value\"\n")

	_, err := Derive(Sources{
		Repo:       "orphan",
		ConfigFile: "config/production.toml",
		RepoRoot:   repoRoot,
	}, manifest.ConfigMap{})
	if err == nil {
		t.Fatal("expected an error when no base URL can be derived or configured")
	}
}

func TestLoadMissingFileIsNotAnError(t *testing.T) {
	got, err := Load(filepath.Join(t.TempDir(), "absent.yaml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(got.Values) != 0 || len(got.ExtraBaseURLs) != 0 {
		t.Errorf("expected a zero config map, got %+v", got)
	}
}

func TestRenderRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config-map.yaml")
	want := manifest.ConfigMap{
		Repo:          "catalog-service",
		Values:        map[string]string{"config.Config.OrdersServiceURL": "http://read/"},
		BaseURLs:      []string{"http://card/"},
		ExtraBaseURLs: []string{"https://catalog.example.com/"},
	}

	if err := Render(path, want); err != nil {
		t.Fatalf("Render: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got.Repo != want.Repo ||
		got.Values["config.Config.OrdersServiceURL"] != "http://read/" ||
		len(got.BaseURLs) != 1 || len(got.ExtraBaseURLs) != 1 {
		t.Errorf("round trip lost data: %+v", got)
	}
}
