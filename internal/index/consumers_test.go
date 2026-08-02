package index

import (
	"sort"
	"testing"
)

// TestConsumersOfRealRoute answers the second of the two questions the workspace
// issue names: change this endpoint, and who is affected.
//
// The query is accepted as a registered pattern, a concrete path, or a full URL,
// because whoever is about to edit a handler knows the pattern, while whoever is
// reading a log line knows the concrete path.
func TestConsumersOfRealRoute(t *testing.T) {
	idx := mustIndex(t)

	tests := []struct {
		name   string
		route  string
		method string
	}{
		{"registered pattern", "/:tenant/v1/catalog/:catalog_id", "POST"},
		{"concrete path", "/en/v1/catalog/featured", "POST"},
		{"full URL", "http://10.0.0.10/en/v1/catalog/featured", "POST"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := idx.ConsumersOf(tc.route, tc.method)
			if len(got) != 1 {
				t.Fatalf("got %d consumers, want 1: %+v", len(got), got)
			}
			c := got[0]
			if c.Repo != "orders-service" {
				t.Errorf("consumer repo = %q, want orders-service", c.Repo)
			}
			if c.Function != "fetchFeaturedFromCatalogAPI" {
				t.Errorf("consumer function = %q, want fetchFeaturedFromCatalogAPI", c.Function)
			}
			if c.CallSite.File != "model/featured.go" || c.CallSite.Line == 0 {
				t.Errorf("call site = %+v, want model/featured.go with a line", c.CallSite)
			}
			// Entry points are what make this an impact answer rather than a
			// pointer: they name the handlers in the consumer that a change here
			// would actually surface through.
			if len(c.EntryPoints) == 0 {
				t.Error("consumer has no entry points; the blast radius is unknown")
			}
		})
	}
}

func TestConsumersMethodFilter(t *testing.T) {
	idx := mustIndex(t)

	// Only the POST registration is called across repos; the GET on the same
	// pattern has no cross-repo consumer.
	if got := idx.ConsumersOf("/:tenant/v1/catalog/:catalog_id", "GET"); len(got) != 0 {
		t.Errorf("GET on the catalog route reported %d consumers, want 0: %+v", len(got), got)
	}
	if got := idx.ConsumersOf("/:tenant/v1/catalog/:catalog_id", ""); len(got) != 1 {
		t.Errorf("unfiltered lookup reported %d consumers, want 1", len(got))
	}
}

func TestConsumersOfUnusedRoute(t *testing.T) {
	idx := mustIndex(t)

	// A route no registered repo calls is the safe-to-change case, and must be
	// reported as empty rather than as unknown.
	if got := idx.ConsumersOf("/v1/card/leaderboard", "GET"); len(got) != 0 {
		t.Errorf("expected no consumers, got %+v", got)
	}
}

// TestConsumersFanIn is where this lookup earns its place: a shared service needs
// every caller listed, not the first one found.
func TestConsumersFanIn(t *testing.T) {
	idx := fixtureIndex(t)

	got := idx.ConsumersOf("/v1/card/:card_id", "GET")
	if len(got) != 2 {
		t.Fatalf("got %d consumers of svc-cards, want 2: %+v", len(got), got)
	}

	repos := []string{got[0].Repo, got[1].Repo}
	sort.Strings(repos)
	if repos[0] != "svc-gateway" || repos[1] != "svc-users" {
		t.Errorf("consumers = %v, want [svc-gateway svc-users]", repos)
	}
}

// TestConsumersDoNotLeakAcrossRepos guards the mirror of the owner-lookup risk: a
// path served by one repo must not pick up callers of a same-shaped path elsewhere.
func TestConsumersDoNotLeakAcrossRepos(t *testing.T) {
	idx := fixtureIndex(t)

	got := idx.ConsumersOf("/v1/user/:user_id", "GET")
	if len(got) != 1 {
		t.Fatalf("got %d consumers of svc-users, want 1: %+v", len(got), got)
	}
	if got[0].Repo != "svc-gateway" {
		t.Errorf("consumer = %q, want svc-gateway", got[0].Repo)
	}
	if got[0].TargetRepo != "svc-users" {
		t.Errorf("target = %q, want svc-users", got[0].TargetRepo)
	}
}

func TestConsumersAreDeterministicallyOrdered(t *testing.T) {
	idx := fixtureIndex(t)

	first := idx.ConsumersOf("/v1/card/:card_id", "GET")
	for i := 0; i < 5; i++ {
		again := idx.ConsumersOf("/v1/card/:card_id", "GET")
		for j := range first {
			if first[j].Repo != again[j].Repo || first[j].CallSite != again[j].CallSite {
				t.Fatalf("consumer order is not stable across calls: %+v vs %+v", first, again)
			}
		}
	}
}
