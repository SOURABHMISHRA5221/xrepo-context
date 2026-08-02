package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// realWorkspace points at the pilot's actual registry so these tests exercise the
// generated manifests rather than a fixture that could drift from them.
const realWorkspace = "../../workspace.yaml"

func mustIndex(t *testing.T) *Index {
	t.Helper()
	idx, err := New(realWorkspace)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return idx
}

func TestOwnerOfRoute(t *testing.T) {
	idx := mustIndex(t)

	tests := []struct {
		name        string
		route       string
		method      string
		wantRepo    string
		wantPattern string
		wantCount   int
	}{
		{
			// The whole point of the pilot: a concrete, dynamically built URL
			// resolves to the parameterized route that serves it.
			name:        "full URL with parameterized target",
			route:       "http://10.0.0.10/en/v1/catalog/featured",
			method:      "POST",
			wantRepo:    "catalog-service",
			wantPattern: "/:tenant/v1/catalog/:catalog_id",
			wantCount:   1,
		},
		{
			name:        "bare concrete path",
			route:       "/en/v1/catalog/featured",
			method:      "GET",
			wantRepo:    "catalog-service",
			wantPattern: "/:tenant/v1/catalog/:catalog_id",
			wantCount:   1,
		},
		{
			name:        "registered pattern looked up verbatim",
			route:       "/:tenant/v1/catalog/:catalog_id",
			method:      "POST",
			wantRepo:    "catalog-service",
			wantPattern: "/:tenant/v1/catalog/:catalog_id",
			wantCount:   1,
		},
		{
			name:      "both verbs when no method filter is given",
			route:     "/en/v1/catalog/featured",
			wantCount: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			owners := idx.OwnerOfRoute(tc.route, tc.method)
			if len(owners) != tc.wantCount {
				t.Fatalf("got %d owners, want %d: %+v", len(owners), tc.wantCount, owners)
			}
			if tc.wantRepo == "" {
				return
			}
			if owners[0].Repo != tc.wantRepo {
				t.Errorf("repo = %q, want %q", owners[0].Repo, tc.wantRepo)
			}
			if owners[0].Route != tc.wantPattern {
				t.Errorf("route = %q, want %q", owners[0].Route, tc.wantPattern)
			}
		})
	}
}

func TestOwnerOfUnknownRoute(t *testing.T) {
	idx := mustIndex(t)
	if owners := idx.OwnerOfRoute("/nothing/serves/this", "GET"); len(owners) != 0 {
		t.Errorf("expected no owners, got %+v", owners)
	}
}

func TestDependenciesOf(t *testing.T) {
	idx := mustIndex(t)

	deps := idx.DependenciesOf("orders-service")
	if len(deps) == 0 {
		t.Fatal("expected orders-service to depend on catalog-service")
	}
	found := false
	for _, d := range deps {
		if d.SourceFunction == "fetchFeaturedFromCatalogAPI" && d.TargetRepo == "catalog-service" {
			found = true
		}
	}
	if !found {
		t.Errorf("catalog dependency missing from %+v", deps)
	}

	if got := idx.DependenciesOf("not-registered"); len(got) != 0 {
		t.Errorf("unregistered repo should have no dependencies, got %+v", got)
	}
}

// TestRefreshIsContentAddressed checks the refresh contract: rebuild when manifest
// contents change, and not otherwise. This is what keeps the index from being
// rebuilt on every lookup.
func TestRefreshIsContentAddressed(t *testing.T) {
	idx := mustIndex(t)

	changed, err := idx.Refresh()
	if err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if changed {
		t.Error("refresh rebuilt the index even though no manifest changed")
	}

	// Rewriting a manifest with identical bytes must not trigger a rebuild.
	entry, ok := idx.WorkspaceEntryFor("catalog-service")
	if !ok {
		t.Fatal("catalog-service not in registry")
	}
	path := filepath.Join(entry.Manifests, "routes.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	if err := os.WriteFile(path, original, 0o644); err != nil {
		t.Fatalf("rewrite manifest: %v", err)
	}
	changed, err = idx.Refresh()
	if err != nil {
		t.Fatalf("Refresh after identical rewrite: %v", err)
	}
	if changed {
		t.Error("identical rewrite triggered a rebuild")
	}

	// A real content change must trigger one. Restored via t.Cleanup so a
	// failure part-way through cannot leave the pilot's manifests modified.
	t.Cleanup(func() { _ = os.WriteFile(path, original, 0o644) })

	var doc map[string]any
	if err := json.Unmarshal(original, &doc); err != nil {
		t.Fatalf("decode manifest: %v", err)
	}
	doc["scratch_marker"] = "changed"
	mutated, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("encode manifest: %v", err)
	}
	if err := os.WriteFile(path, mutated, 0o644); err != nil {
		t.Fatalf("write mutated manifest: %v", err)
	}

	changed, err = idx.Refresh()
	if err != nil {
		t.Fatalf("Refresh after change: %v", err)
	}
	if !changed {
		t.Error("content change did not trigger a rebuild")
	}
}

func TestReposAndLookup(t *testing.T) {
	idx := mustIndex(t)

	repos := idx.Repos()
	if len(repos) != 2 {
		t.Fatalf("expected 2 registered repos, got %d", len(repos))
	}
	if _, ok := idx.Repo("catalog-service"); !ok {
		t.Error("catalog-service should be resolvable by name")
	}
	if _, ok := idx.Repo("nope"); ok {
		t.Error("unregistered repo should not resolve")
	}

	// Repos() must hand back a copy: a caller mutating the slice must not corrupt
	// the shared index.
	repos[0].Name = "mutated"
	if again := idx.Repos(); again[0].Name == "mutated" {
		t.Error("Repos() exposed internal state to mutation")
	}
}

func TestLoadWorkspaceErrors(t *testing.T) {
	if _, err := LoadWorkspace(filepath.Join(t.TempDir(), "missing.yaml")); err == nil {
		t.Error("expected an error for a missing registry")
	}

	empty := filepath.Join(t.TempDir(), "empty.yaml")
	if err := os.WriteFile(empty, []byte("repos: []\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := LoadWorkspace(empty); err == nil {
		t.Error("expected an error for a registry with no repos")
	}
}
