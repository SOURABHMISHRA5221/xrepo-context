// Package resolve turns raw, config-driven URL expressions into concrete paths and
// matches them against other repos' registered routes.
//
// This is the bridge GitNexus cannot build on its own: its group mode found no
// links between these repos because neither the outbound call nor the target route
// exists in its graph, and even with both present the target is registered with
// parameters (/:tenant/v1/catalog/:catalog_id) that never string-equal the
// concrete path a caller builds (/en/v1/catalog/featured).
package resolve

import (
	"net/url"
	"sort"
	"strings"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// Repo is one registered repository's full set of static facts.
type Repo struct {
	Name      string
	Routes    []manifest.Route
	DependsOn []manifest.Dependency
	Config    manifest.ConfigMap
}

// Resolve produces every cross-repo edge implied by the registered repos.
func Resolve(repos []Repo) []manifest.ResolvedEdge {
	var edges []manifest.ResolvedEdge

	for _, source := range repos {
		for _, dep := range source.DependsOn {
			concrete, confidence, ok := normalizeURL(dep.RawURLExpression, source.Config)
			if !ok {
				continue
			}
			var matched []manifest.ResolvedEdge
			for _, target := range repos {
				if target.Name == source.Name {
					continue
				}
				edge, ok := matchAgainstRepo(source, dep, concrete, confidence, target)
				if ok {
					matched = append(matched, edge)
				}
			}
			if edge, ok := reconcile(matched); ok {
				edges = append(edges, edge)
			}
		}
	}

	sort.Slice(edges, func(i, j int) bool {
		if edges[i].SourceRepo != edges[j].SourceRepo {
			return edges[i].SourceRepo < edges[j].SourceRepo
		}
		if edges[i].SourceCallSite.File != edges[j].SourceCallSite.File {
			return edges[i].SourceCallSite.File < edges[j].SourceCallSite.File
		}
		return edges[i].SourceCallSite.Line < edges[j].SourceCallSite.Line
	})
	return edges
}

// reconcile collapses the candidate targets for one call site into a single edge.
//
// More than one match means two registered repos claim the same address — a
// duplicated alias, or a service renamed while an old entry lingered. Emitting an
// edge per candidate would present a coin flip as two facts, so the edge is kept
// but marked ambiguous with the alternatives named.
func reconcile(matched []manifest.ResolvedEdge) (manifest.ResolvedEdge, bool) {
	switch len(matched) {
	case 0:
		return manifest.ResolvedEdge{}, false
	case 1:
		return matched[0], true
	}

	// Prefer the most specific route so the reported target is the best available
	// guess, but the ambiguity marking is what a caller should act on.
	best := matched[0]
	for _, candidate := range matched[1:] {
		if Specificity(candidate.TargetRoute) > Specificity(best.TargetRoute) {
			best = candidate
		}
	}

	others := make([]string, 0, len(matched)-1)
	for _, candidate := range matched {
		if candidate.TargetRepo != best.TargetRepo {
			others = append(others, candidate.TargetRepo)
		}
	}
	sort.Strings(others)

	best.Confidence = manifest.ConfidenceAmbiguous
	best.AmbiguousWith = others
	return best, true
}

// matchAgainstRepo checks one resolved URL against one candidate target repo.
func matchAgainstRepo(source Repo, dep manifest.Dependency, concrete, confidence string, target Repo) (manifest.ResolvedEdge, bool) {
	path, ok := StripBase(concrete, target.Config.AllBaseURLs())
	if !ok {
		return manifest.ResolvedEdge{}, false
	}

	best := -1
	var bestRoute manifest.Route
	var bestBindings map[string]string

	for _, route := range target.Routes {
		if !MethodsMatch(dep.Method, route.Method) {
			continue
		}
		bindings, matched := MatchPath(route.Pattern, path)
		if !matched {
			continue
		}
		if score := Specificity(route.Pattern); score > best {
			best, bestRoute, bestBindings = score, route, bindings
		}
	}
	if best < 0 {
		return manifest.ResolvedEdge{}, false
	}

	return manifest.ResolvedEdge{
		SourceRepo:     source.Name,
		SourceCallSite: dep.CallSite,
		SourceFunction: dep.ContainingFunction,
		TargetRepo:     target.Name,
		TargetRoute:    bestRoute.Pattern,
		TargetMethod:   bestRoute.Method,
		TargetHandler:  bestRoute.HandlerSymbol,
		NormalizedURL:  concrete,
		Confidence:     confidence,
		ParamBindings:  bestBindings,
	}, true
}

// normalizeURL substitutes known config values into a raw expression.
//
// Terms that are neither string literals nor known config keys become
// unknownSegment: the code puts a runtime value there, and pretending otherwise
// would either drop a real edge or invent a false one.
func normalizeURL(raw string, cfg manifest.ConfigMap) (string, string, bool) {
	var sb strings.Builder
	sawConfig := false

	for _, term := range splitConcat(raw) {
		switch {
		case isQuoted(term):
			sb.WriteString(unquote(term))
		default:
			if value, ok := cfg.Values[term]; ok {
				sb.WriteString(value)
				sawConfig = true
				continue
			}
			sb.WriteString(unknownSegment)
		}
	}

	joined := collapseSlashes(sb.String())
	if !strings.Contains(joined, "://") {
		return "", "", false
	}

	confidence := manifest.ConfidenceLiteral
	if sawConfig {
		confidence = manifest.ConfidenceConfigResolved
	}
	return joined, confidence, true
}

// splitConcat breaks a Go string-concatenation expression into its terms.
// The extractor renders these with single spaces around each "+".
func splitConcat(raw string) []string {
	parts := strings.Split(raw, " + ")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// StripBase returns the path portion of a URL when it is served by one of the
// candidate base URLs, comparing scheme-insensitively on host and port.
func StripBase(concrete string, bases []string) (string, bool) {
	target, err := url.Parse(concrete)
	if err != nil {
		return "", false
	}
	for _, base := range bases {
		b, err := url.Parse(base)
		if err != nil || b.Host == "" {
			continue
		}
		if !strings.EqualFold(b.Host, target.Host) {
			continue
		}
		// A base URL may itself carry a path prefix; require and remove it.
		prefix := strings.Trim(b.Path, "/")
		path := strings.Trim(target.Path, "/")
		if prefix != "" {
			if !strings.HasPrefix(path, prefix) {
				continue
			}
			path = strings.Trim(strings.TrimPrefix(path, prefix), "/")
		}
		return "/" + path, true
	}
	return "", false
}

// MethodsMatch treats Echo's method-agnostic "ANY" registration as matching
// every verb, and an unknown caller verb as matching nothing.
func MethodsMatch(callMethod, routeMethod string) bool {
	if callMethod == "" {
		return false
	}
	if strings.EqualFold(routeMethod, "ANY") {
		return true
	}
	return strings.EqualFold(callMethod, routeMethod)
}

// collapseSlashes removes duplicate separators introduced by joining a base URL
// that ends in "/" with a path fragment that begins with one, without touching
// the "//" in the scheme.
func collapseSlashes(s string) string {
	i := strings.Index(s, "://")
	if i < 0 {
		return squeeze(s)
	}
	return s[:i+3] + squeeze(s[i+3:])
}

func squeeze(s string) string {
	var sb strings.Builder
	prevSlash := false
	for _, r := range s {
		if r == '/' {
			if prevSlash {
				continue
			}
			prevSlash = true
		} else {
			prevSlash = false
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

func isQuoted(s string) bool { return len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' }

func unquote(s string) string {
	if !isQuoted(s) {
		return s
	}
	return strings.ReplaceAll(s[1:len(s)-1], `\"`, `"`)
}
