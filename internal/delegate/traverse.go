package delegate

import (
	"fmt"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// DefaultMaxDepth caps how many repos a single delegation chain may span.
const DefaultMaxDepth = 6

// EdgeSource supplies a repo's outbound edges. The index implements this.
type EdgeSource interface {
	DependenciesOf(repo string) []manifest.ResolvedEdge
}

// Options configures a traversal.
type Options struct {
	// MaxDepth caps chain length. Zero selects DefaultMaxDepth.
	MaxDepth int
	// FromFunction narrows the first hop to edges leaving a specific function,
	// which is how a question about one symbol avoids dragging in every other
	// dependency the repo happens to have.
	FromFunction string
}

// Trace walks the cross-repo graph from a starting repo, returning the ticket with
// the discovered chain appended.
//
// Cycle detection is recursion detection: these two repos genuinely call each other
// in production (orders-service -> catalog-service -> orders-service), so a traversal that
// merely capped depth would still report the same repo twice and invite an agent to
// re-investigate ground it already covered. Refusing re-entry to a visited repo is
// what makes the chain terminate on structure rather than on a timeout.
func Trace(src EdgeSource, ticket Ticket, startRepo string, opts Options) Ticket {
	maxDepth := opts.MaxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}

	visited := map[string]bool{}
	for _, r := range ticket.VisitedRepos() {
		visited[r] = true
	}

	current := ticket
	if !visited[startRepo] {
		current = current.WithHop(Hop{
			Depth: 0,
			Repo:  startRepo,
			Note:  "origin of the reported failure",
		})
		visited[startRepo] = true
	}

	repo := startRepo
	fromFunction := opts.FromFunction

	for depth := 1; ; depth++ {
		if depth >= maxDepth {
			return current.WithOutcome(fmt.Sprintf("%s (%d)", OutcomeDepthCapped, maxDepth))
		}

		candidates := unvisitedTargets(src, repo, fromFunction, visited)
		if len(candidates) == 0 {
			// Distinguish "nothing left to follow" from "everything left is a
			// repo we already visited", because those mean different things to
			// whoever reads the chain.
			if hasEdgeIntoVisited(src, repo, fromFunction, visited) {
				return current.WithOutcome(OutcomeCycleDetected)
			}
			return current.WithOutcome(OutcomeExhausted)
		}

		edge := candidates[0]
		// Branches not taken are recorded on the repo they lead out of, so the
		// chain shows where it chose rather than implying there was no choice.
		if len(candidates) > 1 {
			others := make([]string, 0, len(candidates)-1)
			for _, c := range candidates[1:] {
				others = append(others, c.TargetRepo)
			}
			current = current.withUnexploredOnLast(others)
		}

		hop := edge
		current = current.WithHop(Hop{
			Depth: depth,
			Repo:  edge.TargetRepo,
			Via:   &hop,
			Note: fmt.Sprintf("%s calls %s %s (handler %s) from %s at %s:%d",
				edge.SourceRepo, edge.TargetMethod, edge.TargetRoute, edge.TargetHandler,
				edge.SourceFunction, edge.SourceCallSite.File, edge.SourceCallSite.Line),
		})
		visited[edge.TargetRepo] = true
		repo = edge.TargetRepo
		// Only the first hop is function-scoped; past that, follow the repo.
		fromFunction = ""
	}
}

// unvisitedTargets lists one edge per distinct unvisited target repo.
//
// Two call sites into the same service are one continuation, not two: following
// either lands in the same repo, so reporting the second as an alternative would
// invent a branch that does not exist.
func unvisitedTargets(src EdgeSource, repo, fromFunction string, visited map[string]bool) []manifest.ResolvedEdge {
	seen := map[string]bool{}
	var out []manifest.ResolvedEdge

	for _, e := range src.DependenciesOf(repo) {
		if fromFunction != "" && e.SourceFunction != fromFunction {
			continue
		}
		if visited[e.TargetRepo] || seen[e.TargetRepo] {
			continue
		}
		seen[e.TargetRepo] = true
		out = append(out, e)
	}
	return out
}

// hasEdgeIntoVisited reports whether the only remaining edges lead back into the
// chain, which is the signature of a cycle rather than a dead end.
func hasEdgeIntoVisited(src EdgeSource, repo, fromFunction string, visited map[string]bool) bool {
	for _, e := range src.DependenciesOf(repo) {
		if fromFunction != "" && e.SourceFunction != fromFunction {
			continue
		}
		if visited[e.TargetRepo] {
			return true
		}
	}
	return false
}
