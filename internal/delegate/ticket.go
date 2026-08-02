// Package delegate answers "which other repo is involved" as a single traversal
// over the static cross-repo graph, rather than as a live relay between agents.
package delegate

import (
	"sort"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// Ticket is the correlation object carried through every hop.
//
// It is created once, at the original ask, and threaded through the whole chain.
// No hop re-derives the original question: each one reads this and appends to it,
// which is what keeps a five-hop answer about the same failure as hop one.
type Ticket struct {
	OriginalQuery  string            `json:"original_query"`
	Params         map[string]string `json:"params"`
	ExpectedResult string            `json:"expected_result"`
	ActualResult   string            `json:"actual_result"`
	ChainSoFar     []Hop             `json:"chain_so_far"`
	// Outcome is set when the traversal ends, explaining why it stopped.
	Outcome string `json:"outcome,omitempty"`
}

// Hop is one repository in the delegation chain.
type Hop struct {
	Depth int    `json:"depth"`
	Repo  string `json:"repo"`
	// Via is the edge that led here. Zero-valued on the first hop.
	Via *manifest.ResolvedEdge `json:"via,omitempty"`
	// Note explains what this hop contributes, including why it terminated.
	Note string `json:"note"`
	// Unexplored names the other repos reachable from this one that the chain did
	// not follow.
	//
	// A chain is linear, but the graph is not: a repo calling two services offers
	// two continuations and only one can be taken. Recording the road not taken
	// keeps a partial answer from reading as a complete one — the second
	// dependency is just as likely to hold the fault.
	Unexplored []string `json:"unexplored,omitempty"`
}

// Traversal outcomes.
const (
	OutcomeExhausted     = "exhausted: no further registered dependencies"
	OutcomeDepthCapped   = "halted: hop depth cap reached"
	OutcomeCycleDetected = "halted: cycle detected, repo already in chain"
)

// WithHop returns a copy of the ticket with one hop appended.
//
// The ticket is treated as immutable so a traversal that branches cannot corrupt
// a sibling branch's chain.
func (t Ticket) WithHop(h Hop) Ticket {
	next := t
	next.ChainSoFar = append(append([]Hop{}, t.ChainSoFar...), h)
	return next
}

// withUnexploredOnLast returns a copy of the ticket with unexplored branches
// attached to the most recent hop — the repo those branches lead out of.
func (t Ticket) withUnexploredOnLast(repos []string) Ticket {
	if len(t.ChainSoFar) == 0 || len(repos) == 0 {
		return t
	}
	next := t
	next.ChainSoFar = append([]Hop{}, t.ChainSoFar...)

	last := &next.ChainSoFar[len(next.ChainSoFar)-1]
	merged := append(append([]string{}, last.Unexplored...), repos...)
	sort.Strings(merged)
	last.Unexplored = merged
	return next
}

// WithOutcome returns a copy of the ticket with its terminal outcome recorded.
func (t Ticket) WithOutcome(outcome string) Ticket {
	next := t
	next.Outcome = outcome
	next.ChainSoFar = append([]Hop{}, t.ChainSoFar...)
	return next
}

// VisitedRepos lists the repos already in the chain, oldest first.
func (t Ticket) VisitedRepos() []string {
	out := make([]string, 0, len(t.ChainSoFar))
	for _, h := range t.ChainSoFar {
		out = append(out, h.Repo)
	}
	return out
}
