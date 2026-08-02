package extract

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// fixture writes named Go sources into a temp repo and parses it.
func fixture(t *testing.T, files map[string]string) *ParsedRepo {
	t.Helper()
	root := t.TempDir()
	for name, src := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	repo, err := ParseRepo("fixture", root)
	if err != nil {
		t.Fatalf("ParseRepo: %v", err)
	}
	return repo
}

func TestRoutesExtraction(t *testing.T) {
	repo := fixture(t, map[string]string{
		"main.go": `package main

func initUserSpecificCards(e *echo.Echo) {
	e.GET("/:tenant/v1/catalog/:catalog_id", routes.CatalogDetails)
	e.POST("/:tenant/v1/catalog/:catalog_id", routes.CatalogDetails)
}

func initSpaces(e *echo.Echo) {
	group := e.Group("/:tenant/v1/spaces")
	group.GET("/list", routes.ListSpaces)
}

func initFeed(e *echo.Echo) {
	group := e.Group("/:tenant/v1/reports")
	group.POST("/refresh", routes.RefreshReport)
}

func initInline(e *echo.Echo) {
	e.GET("/health", func(c echo.Context) error { return nil })
}
`,
	})

	routes := Routes(repo)
	got := map[string]string{}
	for _, r := range routes {
		got[r.Method+" "+r.Pattern] = r.HandlerSymbol
	}

	want := map[string]string{
		"GET /:tenant/v1/catalog/:catalog_id":  "routes.CatalogDetails",
		"POST /:tenant/v1/catalog/:catalog_id": "routes.CatalogDetails",
		"GET /:tenant/v1/spaces/list":          "routes.ListSpaces",
		"POST /:tenant/v1/reports/refresh":     "routes.RefreshReport",
		"GET /health":                          "<inline>",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("routes =\n%v\nwant\n%v", got, want)
	}
}

// TestGroupPrefixIsFunctionScoped guards the case that motivated per-function
// scoping: orders-service binds the variable name "group" to two different prefixes
// in the same file.
func TestGroupPrefixIsFunctionScoped(t *testing.T) {
	repo := fixture(t, map[string]string{
		"main.go": `package main

func a(e *echo.Echo) {
	group := e.Group("/first")
	group.GET("/x", routes.A)
}

func b(e *echo.Echo) {
	group := e.Group("/second")
	group.GET("/x", routes.B)
}
`,
	})

	patterns := map[string]bool{}
	for _, r := range Routes(repo) {
		patterns[r.Pattern] = true
	}
	for _, want := range []string{"/first/x", "/second/x"} {
		if !patterns[want] {
			t.Errorf("missing route %q; got %v", want, patterns)
		}
	}
}

// TestURLReductionThroughHelper reproduces the shape of orders-service's
// catalogFeaturedURL: a const path, a config base wrapped in strings.TrimSpace,
// and conditional fallbacks that must not be mistaken for the primary value.
func TestURLReductionThroughHelper(t *testing.T) {
	repo := fixture(t, map[string]string{
		"model/catalog.go": `package model

const catalogFeaturedPath = "en/v1/catalog/featured"

func catalogFeaturedURL() string {
	base := strings.TrimSpace(config.Config.CatalogServiceURL)
	if base == "" {
		base = "https://catalog.example.com/"
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return base + catalogFeaturedPath
}

func fetchFeaturedFromCatalogAPI(ctx context.Context) error {
	url := catalogFeaturedURL()
	payload := map[string]interface{}{
		"completed":     false,
		"seen_ids": []string{},
	}
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(jsonData))
	_ = req
	return err
}
`,
	})

	deps := Dependencies(repo, nil)
	if len(deps) != 1 {
		t.Fatalf("expected 1 dependency, got %d: %+v", len(deps), deps)
	}
	got := deps[0]

	if want := `config.Config.CatalogServiceURL + "en/v1/catalog/featured"`; got.RawURLExpression != want {
		t.Errorf("raw URL = %q, want %q", got.RawURLExpression, want)
	}
	if got.Method != "POST" {
		t.Errorf("method = %q, want POST", got.Method)
	}
	if got.ContainingFunction != "fetchFeaturedFromCatalogAPI" {
		t.Errorf("containing function = %q", got.ContainingFunction)
	}

	wantBody := map[string]any{"completed": false, "seen_ids": []any{}}
	if !reflect.DeepEqual(got.RequestBody, wantBody) {
		t.Errorf("request body = %#v, want %#v", got.RequestBody, wantBody)
	}
}

// TestNonHTTPGetIsIgnored covers the false positive that receiver-name heuristics
// let through: a Redis client's Get(ctx, key) has the same shape as http.Get(url).
func TestNonHTTPGetIsIgnored(t *testing.T) {
	repo := fixture(t, map[string]string{
		"model/card.go": `package model

func FetchStockMarketCard() error {
	data, err := db.GetDbClient().GetNewsRedisClient().Get(context.Background(), redisKey).Result()
	_ = data
	return err
}
`,
	})

	if deps := Dependencies(repo, nil); len(deps) != 0 {
		t.Errorf("expected no dependencies, got %+v", deps)
	}
}

func TestReachabilityFromHandlers(t *testing.T) {
	repo := fixture(t, map[string]string{
		"main.go": `package main

func register(e *echo.Echo) {
	e.GET("/v1/summary", routes.ListOrders)
}
`,
		"routes/summary.go": `package routes

func ListOrders(c echo.Context) error {
	return buildDeck()
}

func buildDeck() error {
	return fetchCatalog()
}

func fetchCatalog() error {
	req, err := http.NewRequest(http.MethodPost, config.Config.CatalogServiceURL+"en/v1/catalog/featured", nil)
	_ = req
	return err
}

func orphaned() error {
	req, err := http.NewRequest(http.MethodGet, config.Config.OtherServiceUrl+"v1/thing", nil)
	_ = req
	return err
}
`,
	})

	routes := Routes(repo)
	deps := Dependencies(repo, routes)

	byFunc := map[string]manifest.Dependency{}
	for _, d := range deps {
		byFunc[d.ContainingFunction] = d
	}

	catalog, ok := byFunc["fetchCatalog"]
	if !ok {
		t.Fatalf("fetchCatalog dependency not extracted: %+v", deps)
	}
	if !catalog.ReachableFromEntryPoint {
		t.Error("fetchCatalog should be reachable through buildDeck from ListOrders")
	}
	if len(catalog.EntryPoints) != 1 || catalog.EntryPoints[0] != "ListOrders" {
		t.Errorf("entry points = %v, want [ListOrders]", catalog.EntryPoints)
	}

	if orphan, ok := byFunc["orphaned"]; ok && orphan.ReachableFromEntryPoint {
		t.Error("orphaned should not be reachable from any handler")
	}
}

func TestSprintfURLIsExpanded(t *testing.T) {
	repo := fixture(t, map[string]string{
		"client.go": `package client

func call() error {
	url := fmt.Sprintf("%sv1/catalog/%s", config.Config.CatalogServiceURL, catalogID)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	_ = req
	return err
}
`,
	})

	deps := Dependencies(repo, nil)
	if len(deps) != 1 {
		t.Fatalf("expected 1 dependency, got %d", len(deps))
	}
	// The config base must survive as a substitutable reference rather than being
	// flattened into an opaque literal.
	if got := deps[0].RawURLExpression; got == "" {
		t.Fatal("no URL expression extracted")
	}
}

func TestTestFilesAndVendorAreSkipped(t *testing.T) {
	repo := fixture(t, map[string]string{
		"main.go":           "package main\n\nfunc register(e *echo.Echo) { e.GET(\"/real\", routes.Real) }\n",
		"main_test.go":      "package main\n\nfunc TestX(e *echo.Echo) { e.GET(\"/from-test\", routes.Test) }\n",
		"vendor/lib/lib.go": "package lib\n\nfunc register(e *echo.Echo) { e.GET(\"/vendored\", routes.Vendored) }\n",
	})

	for _, r := range Routes(repo) {
		if r.Pattern != "/real" {
			t.Errorf("unexpected route %q extracted", r.Pattern)
		}
	}
}
