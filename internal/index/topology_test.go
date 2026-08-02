package index

import (
	"path/filepath"
	"sort"
	"testing"
)

// The sample workspace's two services form a single mutual pair, which never asks
// the aggregation index to hold a repository with two dependents or two
// dependencies. These tests run the same code against a synthetic third service.
const fixtureWorkspace = "testdata/workspace.yaml"

func fixtureIndex(t *testing.T) *Index {
	t.Helper()
	idx, err := New(fixtureWorkspace)
	if err != nil {
		t.Fatalf("New(%s): %v", fixtureWorkspace, err)
	}
	return idx
}

func TestFanOutDependencies(t *testing.T) {
	idx := fixtureIndex(t)

	deps := idx.DependenciesOf("svc-gateway")
	if len(deps) != 2 {
		t.Fatalf("svc-gateway has %d dependencies, want 2: %+v", len(deps), deps)
	}

	targets := []string{deps[0].TargetRepo, deps[1].TargetRepo}
	sort.Strings(targets)
	if targets[0] != "svc-cards" || targets[1] != "svc-users" {
		t.Errorf("targets = %v, want [svc-cards svc-users]", targets)
	}
}

// TestFanInIsVisibleFromBothCallers: a shared service must be reachable from every
// repo that calls it, not only the first one the resolver happened to process.
func TestFanInIsVisibleFromBothCallers(t *testing.T) {
	idx := fixtureIndex(t)

	callers := map[string]bool{}
	for _, e := range idx.Edges() {
		if e.TargetRepo == "svc-cards" {
			callers[e.SourceRepo] = true
		}
	}

	for _, want := range []string{"svc-gateway", "svc-users"} {
		if !callers[want] {
			t.Errorf("svc-cards has no recorded edge from %q; callers seen: %v", want, callers)
		}
	}
}

// TestOwnerLookupIsUnambiguousAcrossThreeRepos guards the risk that grows with
// repo count: a path resolving to more than one owner.
func TestOwnerLookupIsUnambiguousAcrossThreeRepos(t *testing.T) {
	idx := fixtureIndex(t)

	tests := []struct {
		route    string
		wantRepo string
	}{
		{"http://cards.internal/v1/card/abc", "svc-cards"},
		{"http://users.internal/v1/user/xyz", "svc-users"},
		{"http://gateway.internal/v1/home", "svc-gateway"},
	}

	for _, tc := range tests {
		owners := idx.OwnerOfRoute(tc.route, "GET")
		if len(owners) != 1 {
			t.Errorf("%s resolved to %d owners, want 1: %+v", tc.route, len(owners), owners)
			continue
		}
		if owners[0].Repo != tc.wantRepo {
			t.Errorf("%s -> %q, want %q", tc.route, owners[0].Repo, tc.wantRepo)
		}
	}
}

// TestBareRouteDoesNotCollideAcrossRepos: without a host to disambiguate, a path
// that only one repo serves must still resolve to that one repo.
func TestBareRouteDoesNotCollideAcrossRepos(t *testing.T) {
	idx := fixtureIndex(t)

	owners := idx.OwnerOfRoute("/v1/card/abc", "GET")
	if len(owners) != 1 || owners[0].Repo != "svc-cards" {
		t.Errorf("/v1/card/abc resolved to %+v, want exactly svc-cards", owners)
	}
}

func TestThreeRepoIndexLoads(t *testing.T) {
	idx := fixtureIndex(t)

	if got := len(idx.Repos()); got != 3 {
		t.Fatalf("loaded %d repos, want 3", got)
	}
	// gateway->cards, gateway->users, users->cards
	if got := len(idx.Edges()); got != 3 {
		t.Errorf("resolved %d edges, want 3: %+v", got, idx.Edges())
	}
	if _, ok := idx.WorkspaceEntryFor("svc-users"); !ok {
		t.Error("svc-users missing from the registry lookup")
	}
	if _, ok := LoadWorkspace(filepath.Join("testdata", "workspace.yaml")); ok != nil {
		t.Error("fixture registry should load cleanly")
	}
}
