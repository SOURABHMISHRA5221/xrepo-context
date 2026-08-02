package resolve

import "strings"

// unknownSegment marks a URL segment that comes from a runtime value the resolver
// could not substitute. It matches any pattern segment, literal or parameter,
// because the code demonstrably puts *something* there.
//
// The sentinel has to survive being embedded in a URL and parsed back out, which
// rules out both punctuation and control characters. Two earlier forms failed
// here: "?" was swallowed by query-string stripping in splitPath, and a NUL-based
// token made net/url.Parse reject the whole URL, so StripBase returned no match
// and every affected edge vanished without a diagnostic.
const unknownSegment = "__xrepo_unknown__"

// MatchPath reports whether a concrete path satisfies a route pattern, and returns
// the binding of each pattern parameter to the concrete segment that filled it.
//
// Literal equality is not enough for this pilot: orders-service requests
// /en/v1/catalog/featured while catalog-service registers
// /:tenant/v1/catalog/:catalog_id, so both variable segments must bind.
func MatchPath(pattern, concrete string) (map[string]string, bool) {
	patSegs := splitPath(pattern)
	conSegs := splitPath(concrete)

	bindings := map[string]string{}

	for i, ps := range patSegs {
		// Echo's trailing wildcard swallows the remainder of the path.
		if isWildcard(ps) {
			bindings["*"] = strings.Join(conSegs[min(i, len(conSegs)):], "/")
			return bindings, true
		}
		if i >= len(conSegs) {
			return nil, false
		}
		cs := conSegs[i]

		if name, ok := paramName(ps); ok {
			bindings[name] = cs
			continue
		}
		if cs == unknownSegment {
			continue // a runtime value could equal this literal
		}
		if !strings.EqualFold(ps, cs) {
			return nil, false
		}
	}

	if len(conSegs) != len(patSegs) {
		return nil, false
	}
	return bindings, true
}

// Specificity ranks a pattern by how much of it is literal. Higher wins, so a
// concrete path that satisfies several patterns binds to the most specific one.
func Specificity(pattern string) int {
	score := 0
	for _, seg := range splitPath(pattern) {
		if _, isParam := paramName(seg); !isParam && !isWildcard(seg) {
			score++
		}
	}
	return score
}

// paramName recognises Echo's ":name" and the brace form other routers use.
func paramName(seg string) (string, bool) {
	if strings.HasPrefix(seg, ":") && len(seg) > 1 {
		return seg, true
	}
	if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") && len(seg) > 2 {
		return ":" + seg[1:len(seg)-1], true
	}
	return "", false
}

func isWildcard(seg string) bool { return seg == "*" }

// splitPath normalizes a path into segments, dropping any query string and
// ignoring leading, trailing, and repeated separators.
func splitPath(p string) []string {
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	var out []string
	for _, seg := range strings.Split(p, "/") {
		if seg != "" {
			out = append(out, seg)
		}
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
