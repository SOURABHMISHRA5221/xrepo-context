package resolve_test

import (
	"path/filepath"
	"reflect"
	"testing"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/index"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/resolve"
)

// workspacePath points at the real registry so the gate runs against the actual
// generated manifests, not a fixture. A fixture would let the resolver pass while
// the extractor silently stopped producing the expression it depends on.
func workspacePath(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "workspace.yaml")
}

func realEdges(t *testing.T) []manifest.ResolvedEdge {
	t.Helper()
	reg, err := index.LoadWorkspace(workspacePath(t))
	if err != nil {
		t.Fatalf("loading registry: %v", err)
	}
	repos, err := index.LoadRepos(reg)
	if err != nil {
		t.Fatalf("loading repos: %v", err)
	}
	return resolve.Resolve(repos)
}

// TestValidationGate is the pass/fail test for the whole resolver. It runs
// against the sample workspace's generated manifests, so it fails if either the
// extractor or the resolver stops producing the edge end to end.
//
// orders-service builds its URL as config.Config.CatalogServiceURL +
// "en/v1/catalog/featured", so the concrete path never string-equals
// catalog-service's registered /:tenant/v1/catalog/:catalog_id.
func TestValidationGate(t *testing.T) {
	edges := realEdges(t)

	var found *manifest.ResolvedEdge
	for i := range edges {
		e := edges[i]
		if e.SourceRepo == "orders-service" &&
			e.SourceFunction == "fetchFeaturedFromCatalogAPI" &&
			e.TargetRepo == "catalog-service" {
			found = &edges[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("VALIDATION GATE FAILED: no edge from fetchFeaturedFromCatalogAPI to catalog-service.\nresolved edges: %+v", edges)
	}

	if got, want := found.TargetRoute, "/:tenant/v1/catalog/:catalog_id"; got != want {
		t.Errorf("target route = %q, want %q", got, want)
	}
	if got, want := found.TargetHandler, "routes.CatalogDetails"; got != want {
		t.Errorf("target handler = %q, want %q", got, want)
	}
	if got, want := found.TargetMethod, "POST"; got != want {
		t.Errorf("target method = %q, want %q", got, want)
	}
	if got, want := found.Confidence, manifest.ConfidenceConfigResolved; got != want {
		t.Errorf("confidence = %q, want %q", got, want)
	}

	// The bindings are what make the match auditable: they show the resolver
	// matched by parameter position rather than by luck.
	wantBindings := map[string]string{":tenant": "en", ":catalog_id": "featured"}
	for param, want := range wantBindings {
		if got := found.ParamBindings[param]; got != want {
			t.Errorf("binding %s = %q, want %q", param, got, want)
		}
	}
}

// TestGateEdgeIsGroundedInSource guards the extractor half of the gate: the raw
// expression must survive as written, since that is what the resolver substitutes
// config values into.
func TestGateEdgeIsGroundedInSource(t *testing.T) {
	reg, err := index.LoadWorkspace(workspacePath(t))
	if err != nil {
		t.Fatalf("loading registry: %v", err)
	}
	repos, err := index.LoadRepos(reg)
	if err != nil {
		t.Fatalf("loading repos: %v", err)
	}

	const wantExpr = `config.Config.CatalogServiceURL + "en/v1/catalog/featured"`

	for _, repo := range repos {
		if repo.Name != "orders-service" {
			continue
		}
		for _, dep := range repo.DependsOn {
			if dep.ContainingFunction != "fetchFeaturedFromCatalogAPI" {
				continue
			}
			if dep.RawURLExpression != wantExpr {
				t.Errorf("raw URL expression = %q, want %q", dep.RawURLExpression, wantExpr)
			}
			if dep.Method != "POST" {
				t.Errorf("method = %q, want POST", dep.Method)
			}
			if !dep.ReachableFromEntryPoint {
				t.Error("expected the catalog call to be reachable from a route handler")
			}
			return
		}
		t.Fatal("no dependency extracted for fetchFeaturedFromCatalogAPI")
	}
	t.Fatal("orders-service not present in registry")
}

// TestCycleIsDetectedInStaticEdges records that these two repos genuinely call each
// other in production. The delegation traversal must therefore handle a real cycle,
// not just a synthetic one.
func TestCycleIsDetectedInStaticEdges(t *testing.T) {
	edges := realEdges(t)

	forward, backward := false, false
	for _, e := range edges {
		if e.SourceRepo == "orders-service" && e.TargetRepo == "catalog-service" {
			forward = true
		}
		if e.SourceRepo == "catalog-service" && e.TargetRepo == "orders-service" {
			backward = true
		}
	}
	if !forward || !backward {
		t.Fatalf("expected a cycle between the two repos; forward=%v backward=%v", forward, backward)
	}
}

// TestReplayTagMatchesTheRealProductionPayload closes a gap the unit tests cannot
// see: replay_test.go builds its own copy of the catalog body, so it would keep
// passing if the source payload changed and the tag went stale — while every real
// replay silently started being refused.
//
// This pins three things together against the real manifests: what
// fetchFeaturedFromCatalogAPI sends, what the tag on CatalogDetails authorizes,
// and that they are the same object.
func TestReplayTagMatchesTheRealProductionPayload(t *testing.T) {
	reg, err := index.LoadWorkspace(workspacePath(t))
	if err != nil {
		t.Fatalf("loading registry: %v", err)
	}
	repos, err := index.LoadRepos(reg)
	if err != nil {
		t.Fatalf("loading repos: %v", err)
	}

	var sent map[string]any
	var authorized *manifest.ReplayTag

	for _, r := range repos {
		if r.Name == "orders-service" {
			for _, d := range r.DependsOn {
				if d.ContainingFunction == "fetchFeaturedFromCatalogAPI" {
					sent = d.RequestBody
				}
			}
		}
		if r.Name == "catalog-service" {
			for _, rt := range r.Routes {
				if rt.Pattern == "/:tenant/v1/catalog/:catalog_id" && rt.Method == "POST" {
					authorized = rt.SafeToReplay
				}
			}
		}
	}

	if sent == nil {
		t.Fatal("no request body extracted for fetchFeaturedFromCatalogAPI")
	}
	if authorized == nil {
		t.Fatal("POST /:tenant/v1/catalog/:catalog_id carries no safe-to-replay tag")
	}
	if !reflect.DeepEqual(authorized.RequiredBody, sent) {
		t.Errorf("the tag authorizes %v but the code sends %v; every real replay would be refused",
			authorized.RequiredBody, sent)
	}
}

// TestReplayCoverageOfRealEdges records how much of the actual cross-repo surface
// the replay tool can act on, so "the mechanism works" is never mistaken for
// "every edge is diagnosable".
func TestReplayCoverageOfRealEdges(t *testing.T) {
	reg, err := index.LoadWorkspace(workspacePath(t))
	if err != nil {
		t.Fatalf("loading registry: %v", err)
	}
	repos, err := index.LoadRepos(reg)
	if err != nil {
		t.Fatalf("loading repos: %v", err)
	}
	edges := resolve.Resolve(repos)

	routes := map[string]manifest.Route{}
	for _, r := range repos {
		for _, rt := range r.Routes {
			routes[r.Name+" "+rt.Method+" "+rt.Pattern] = rt
		}
	}

	replayable := 0
	for _, e := range edges {
		if rt, ok := routes[e.TargetRepo+" "+e.TargetMethod+" "+e.TargetRoute]; ok && rt.SafeToReplay != nil {
			replayable++
		}
	}

	// One of the two real edges is replayable. The other (SyncSeenItems ->
	// orders-service) builds its body from a runtime value, so no payload-scoped tag
	// can ever cover it, and it is a read-ack write besides. If this ratio moves,
	// the coverage claim in the README needs revisiting.
	if len(edges) != 2 || replayable != 1 {
		t.Errorf("replay coverage changed: %d of %d edges replayable, expected 1 of 2", replayable, len(edges))
	}
}
