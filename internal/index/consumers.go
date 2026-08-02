package index

import (
	"sort"
	"strings"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/resolve"
)

// Consumer is one cross-repo caller of a route: who calls it, from where, and
// which of their entry points a change would surface through.
type Consumer struct {
	Repo     string            `json:"repo"`
	Function string            `json:"function"`
	CallSite manifest.CallSite `json:"call_site"`
	// EntryPoints names the handlers in the consuming repo that transitively
	// reach this call. Without them the answer is "this repo is affected", which
	// is rarely actionable; with them it is "these endpoints are affected".
	EntryPoints   []string `json:"entry_points,omitempty"`
	TargetRepo    string   `json:"target_repo"`
	TargetRoute   string   `json:"target_route"`
	TargetMethod  string   `json:"target_method"`
	TargetHandler string   `json:"target_handler"`
	Confidence    string   `json:"confidence"`
}

// ConsumersOf answers "if I change this endpoint, who is affected".
//
// The route may be given as a registered pattern, a concrete path, or a full URL.
// Someone about to edit a handler knows the pattern; someone reading a log line
// knows the concrete path, and both should reach the same answer.
//
// An empty result means no registered repo calls this route — which is a real
// answer (the endpoint is safe to change as far as the workspace knows), not an
// absence of information. It is still bounded by what is registered: an unlisted
// repo or a non-HTTP consumer is invisible here.
func (i *Index) ConsumersOf(route, method string) []Consumer {
	i.mu.RLock()
	defer i.mu.RUnlock()

	var out []Consumer
	for _, edge := range i.edges {
		if method != "" && !resolve.MethodsMatch(method, edge.TargetMethod) {
			continue
		}
		if !i.routeMatchesEdge(route, edge) {
			continue
		}
		out = append(out, Consumer{
			Repo:          edge.SourceRepo,
			Function:      edge.SourceFunction,
			CallSite:      edge.SourceCallSite,
			EntryPoints:   i.entryPointsFor(edge),
			TargetRepo:    edge.TargetRepo,
			TargetRoute:   edge.TargetRoute,
			TargetMethod:  edge.TargetMethod,
			TargetHandler: edge.TargetHandler,
			Confidence:    edge.Confidence,
		})
	}

	// Stable ordering so repeated lookups and diffed output do not churn.
	sort.Slice(out, func(a, b int) bool {
		if out[a].Repo != out[b].Repo {
			return out[a].Repo < out[b].Repo
		}
		if out[a].CallSite.File != out[b].CallSite.File {
			return out[a].CallSite.File < out[b].CallSite.File
		}
		return out[a].CallSite.Line < out[b].CallSite.Line
	})
	return out
}

// routeMatchesEdge decides whether a query names the route an edge targets.
//
// Caller must hold at least a read lock.
func (i *Index) routeMatchesEdge(route string, edge manifest.ResolvedEdge) bool {
	if strings.EqualFold(route, edge.TargetRoute) {
		return true
	}

	// Strip the target repo's own base URL so a full URL and a bare path are
	// treated alike, then match through the same parameter-aware matcher the
	// resolver used to build the edge.
	path := route
	for _, repo := range i.repos {
		if repo.Name != edge.TargetRepo {
			continue
		}
		if stripped, ok := resolve.StripBase(route, repo.Config.AllBaseURLs()); ok {
			path = stripped
		}
		break
	}

	_, ok := resolve.MatchPath(edge.TargetRoute, path)
	return ok
}

// entryPointsFor recovers the consuming repo's entry points for an edge by
// locating the dependency it was built from.
//
// Caller must hold at least a read lock.
func (i *Index) entryPointsFor(edge manifest.ResolvedEdge) []string {
	for _, repo := range i.repos {
		if repo.Name != edge.SourceRepo {
			continue
		}
		for _, dep := range repo.DependsOn {
			if dep.CallSite == edge.SourceCallSite {
				return dep.EntryPoints
			}
		}
		break
	}
	return nil
}
