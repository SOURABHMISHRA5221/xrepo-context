package delegate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// stubEdges is an in-memory EdgeSource for synthetic topologies.
type stubEdges map[string][]manifest.ResolvedEdge

func (s stubEdges) DependenciesOf(repo string) []manifest.ResolvedEdge { return s[repo] }

func edge(from, to string) manifest.ResolvedEdge {
	return manifest.ResolvedEdge{
		SourceRepo:     from,
		SourceFunction: from + "Handler",
		TargetRepo:     to,
		TargetRoute:    "/v1/" + to,
		TargetMethod:   "POST",
		TargetHandler:  "routes." + to,
	}
}

func newTicket() Ticket {
	return Ticket{
		OriginalQuery:  "why is the catalog data on OrderSummary wrong",
		Params:         map[string]string{"request_id": "abc123"},
		ExpectedResult: "7",
		ActualResult:   "0",
	}
}

// TestCycleDoesNotRunaway covers mutually-calling services, which are ordinary
// rather than pathological: the sample workspace contains such a pair. Without a
// visited set the walk would alternate between them until the depth cap, reporting
// each repository repeatedly.
func TestCycleDoesNotRunaway(t *testing.T) {
	src := stubEdges{
		"orders-service":  {edge("orders-service", "catalog-service")},
		"catalog-service": {edge("catalog-service", "orders-service")},
	}

	got := Trace(src, newTicket(), "orders-service", Options{})

	if got.Outcome != OutcomeCycleDetected {
		t.Errorf("outcome = %q, want %q", got.Outcome, OutcomeCycleDetected)
	}
	assertNoRepeatedRepo(t, got)
	if want := []string{"orders-service", "catalog-service"}; !equalStrings(got.VisitedRepos(), want) {
		t.Errorf("chain = %v, want %v", got.VisitedRepos(), want)
	}
}

// TestSelfLoopIsRefused covers a repo that resolves an edge to itself.
func TestSelfLoopIsRefused(t *testing.T) {
	src := stubEdges{"a": {edge("a", "a")}}

	got := Trace(src, newTicket(), "a", Options{})

	assertNoRepeatedRepo(t, got)
	if len(got.ChainSoFar) != 1 {
		t.Errorf("chain length = %d, want 1", len(got.ChainSoFar))
	}
}

// TestLongCycleIsRefused covers a cycle that closes after several distinct repos,
// which a naive "did I just come from there" check would miss.
func TestLongCycleIsRefused(t *testing.T) {
	src := stubEdges{
		"a": {edge("a", "b")},
		"b": {edge("b", "c")},
		"c": {edge("c", "d")},
		"d": {edge("d", "a")},
	}

	got := Trace(src, newTicket(), "a", Options{})

	if got.Outcome != OutcomeCycleDetected {
		t.Errorf("outcome = %q, want %q", got.Outcome, OutcomeCycleDetected)
	}
	assertNoRepeatedRepo(t, got)
}

func TestDepthCapHalts(t *testing.T) {
	src := stubEdges{}
	for i := 0; i < 20; i++ {
		from, to := fmt.Sprintf("r%d", i), fmt.Sprintf("r%d", i+1)
		src[from] = []manifest.ResolvedEdge{edge(from, to)}
	}

	got := Trace(src, newTicket(), "r0", Options{MaxDepth: 3})

	if !strings.Contains(got.Outcome, OutcomeDepthCapped) {
		t.Errorf("outcome = %q, want it to report the depth cap", got.Outcome)
	}
	if len(got.ChainSoFar) != 3 {
		t.Errorf("chain length = %d, want 3", len(got.ChainSoFar))
	}
	assertNoRepeatedRepo(t, got)
}

func TestDepthCapIsConfigurable(t *testing.T) {
	src := stubEdges{}
	for i := 0; i < 20; i++ {
		from, to := fmt.Sprintf("r%d", i), fmt.Sprintf("r%d", i+1)
		src[from] = []manifest.ResolvedEdge{edge(from, to)}
	}

	for _, depth := range []int{2, 4, 6} {
		got := Trace(src, newTicket(), "r0", Options{MaxDepth: depth})
		if len(got.ChainSoFar) != depth {
			t.Errorf("MaxDepth %d produced a chain of %d", depth, len(got.ChainSoFar))
		}
	}
}

func TestExhaustedIsDistinctFromCycle(t *testing.T) {
	src := stubEdges{"a": {edge("a", "b")}}

	got := Trace(src, newTicket(), "a", Options{})

	if got.Outcome != OutcomeExhausted {
		t.Errorf("outcome = %q, want %q", got.Outcome, OutcomeExhausted)
	}
}

// TestTicketIsCarriedNotRederived asserts the correlation object survives every
// hop intact, which is what stops a later hop from investigating a different
// question than the one originally asked.
func TestTicketIsCarriedNotRederived(t *testing.T) {
	src := stubEdges{
		"a": {edge("a", "b")},
		"b": {edge("b", "c")},
	}
	start := newTicket()

	got := Trace(src, start, "a", Options{})

	if got.OriginalQuery != start.OriginalQuery {
		t.Errorf("original query changed: %q", got.OriginalQuery)
	}
	if got.ExpectedResult != start.ExpectedResult || got.ActualResult != start.ActualResult {
		t.Error("expected/actual result did not survive the chain")
	}
	if got.Params["request_id"] != "abc123" {
		t.Error("params did not survive the chain")
	}
	if len(got.ChainSoFar) != 3 {
		t.Fatalf("chain length = %d, want 3", len(got.ChainSoFar))
	}
	for i, hop := range got.ChainSoFar {
		if hop.Depth != i {
			t.Errorf("hop %d has depth %d", i, hop.Depth)
		}
	}
}

// TestTraceDoesNotMutateInputTicket guards the immutability the branching relies on.
func TestTraceDoesNotMutateInputTicket(t *testing.T) {
	src := stubEdges{"a": {edge("a", "b")}, "b": {edge("b", "c")}}
	start := newTicket()

	_ = Trace(src, start, "a", Options{})

	if len(start.ChainSoFar) != 0 {
		t.Errorf("input ticket was mutated: chain now has %d hops", len(start.ChainSoFar))
	}
}

// TestFromFunctionScopesFirstHop checks that a question about one symbol does not
// drag in every other dependency the repo happens to have.
func TestFromFunctionScopesFirstHop(t *testing.T) {
	catalog := edge("orders-service", "catalog-service")
	catalog.SourceFunction = "fetchFeaturedFromCatalogAPI"
	unrelated := edge("orders-service", "identity-service")
	unrelated.SourceFunction = "ToggleFeature"

	src := stubEdges{"orders-service": {unrelated, catalog}}

	got := Trace(src, newTicket(), "orders-service", Options{FromFunction: "fetchFeaturedFromCatalogAPI"})

	if len(got.ChainSoFar) != 2 {
		t.Fatalf("chain length = %d, want 2", len(got.ChainSoFar))
	}
	if got.ChainSoFar[1].Repo != "catalog-service" {
		t.Errorf("second hop = %q, want catalog-service", got.ChainSoFar[1].Repo)
	}
}

func assertNoRepeatedRepo(t *testing.T, ticket Ticket) {
	t.Helper()
	seen := map[string]bool{}
	for _, hop := range ticket.ChainSoFar {
		if seen[hop.Repo] {
			t.Fatalf("repo %q appears twice in the chain: %v", hop.Repo, ticket.VisitedRepos())
		}
		seen[hop.Repo] = true
	}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
