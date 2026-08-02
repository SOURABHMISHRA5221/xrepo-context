package delegate

import (
	"testing"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// A two-service workspace has one outbound edge per repository, so the traversal
// never has to choose. Fan-out breaks that: a repository calling two services
// offers two continuations, and a chain can only follow one.
//
// Silently following the first would be the dangerous outcome — an agent would be
// handed a chain that reads as complete while a second dependency, equally likely
// to hold the fault, was never mentioned.

// TestFanOutReportsUnexploredBranches covers one repo depending on two others.
func TestFanOutReportsUnexploredBranches(t *testing.T) {
	src := stubEdges{
		"gateway": {edge("gateway", "cards"), edge("gateway", "users")},
	}

	got := Trace(src, newTicket(), "gateway", Options{})

	origin := got.ChainSoFar[0]
	if origin.Repo != "gateway" {
		t.Fatalf("first hop = %q, want gateway", origin.Repo)
	}

	followed := got.ChainSoFar[1].Repo
	unexplored := origin.Unexplored

	if len(unexplored) != 1 {
		t.Fatalf("expected 1 unexplored branch from gateway, got %v", unexplored)
	}
	if unexplored[0] == followed {
		t.Errorf("the followed branch %q was also reported as unexplored", followed)
	}
	// Between them, the two must account for both dependencies.
	seen := map[string]bool{followed: true, unexplored[0]: true}
	for _, want := range []string{"cards", "users"} {
		if !seen[want] {
			t.Errorf("dependency on %q appears in neither the chain nor the unexplored list", want)
		}
	}
}

// TestFanInIsReachableFromEitherCaller covers two repos depending on one, which is
// how a shared service shows up. Each caller must reach it independently.
func TestFanInIsReachableFromEitherCaller(t *testing.T) {
	src := stubEdges{
		"read":  {edge("read", "cards")},
		"write": {edge("write", "cards")},
	}

	for _, caller := range []string{"read", "write"} {
		got := Trace(src, newTicket(), caller, Options{})
		if len(got.ChainSoFar) != 2 {
			t.Fatalf("from %s: chain length %d, want 2", caller, len(got.ChainSoFar))
		}
		if got.ChainSoFar[1].Repo != "cards" {
			t.Errorf("from %s: reached %q, want cards", caller, got.ChainSoFar[1].Repo)
		}
		if got.Outcome != OutcomeExhausted {
			t.Errorf("from %s: outcome = %q, want %q", caller, got.Outcome, OutcomeExhausted)
		}
	}
}

// TestDiamondTopologyTerminates: two paths converge on one repo. The visited set
// must stop the second arrival without reporting a cycle that does not exist.
func TestDiamondTopologyTerminates(t *testing.T) {
	src := stubEdges{
		"gateway": {edge("gateway", "read"), edge("gateway", "write")},
		"read":    {edge("read", "cards")},
		"write":   {edge("write", "cards")},
		"cards":   {},
	}

	got := Trace(src, newTicket(), "gateway", Options{})

	assertNoRepeatedRepo(t, got)
	if got.Outcome == "" {
		t.Error("traversal ended without recording an outcome")
	}
}

// TestFanOutWithCycleStillTerminates combines both hazards: a branching graph
// where one branch leads back into the chain.
func TestFanOutWithCycleStillTerminates(t *testing.T) {
	src := stubEdges{
		"read":  {edge("read", "cards"), edge("read", "users")},
		"cards": {edge("cards", "read")},
		"users": {edge("users", "read")},
	}

	got := Trace(src, newTicket(), "read", Options{MaxDepth: 10})

	assertNoRepeatedRepo(t, got)
	if len(got.ChainSoFar) > 3 {
		t.Errorf("chain grew to %d hops in a 3-repo graph: %v", len(got.ChainSoFar), got.VisitedRepos())
	}
}

// TestUnexploredIsEmptyWhenThereIsNoChoice keeps the field from becoming noise on
// linear graphs, where there is no choice to report.
func TestUnexploredIsEmptyWhenThereIsNoChoice(t *testing.T) {
	src := stubEdges{
		"read":  {edge("read", "cards")},
		"cards": {},
	}

	got := Trace(src, newTicket(), "read", Options{})

	for _, hop := range got.ChainSoFar {
		if len(hop.Unexplored) != 0 {
			t.Errorf("hop %s reported unexplored branches %v on a linear graph", hop.Repo, hop.Unexplored)
		}
	}
}

// TestEdgesToSameRepoCountOnce: two call sites into one service are one branch,
// not two, so they must not be reported as an unexplored alternative.
func TestEdgesToSameRepoCountOnce(t *testing.T) {
	first := edge("read", "cards")
	first.SourceFunction = "fetchCatalog"
	second := edge("read", "cards")
	second.SourceFunction = "fetchLeaderboard"

	src := stubEdges{"read": {first, second}, "cards": {}}

	got := Trace(src, newTicket(), "read", Options{})

	if len(got.ChainSoFar[0].Unexplored) != 0 {
		t.Errorf("a second call site into the same repo was reported as a branch: %v",
			got.ChainSoFar[0].Unexplored)
	}
}

var _ = manifest.ResolvedEdge{}
