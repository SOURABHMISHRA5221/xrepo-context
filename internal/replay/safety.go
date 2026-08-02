// Package replay re-issues a downstream call to decide whether a fault is local
// or downstream.
//
// Replay is opt-in per route and per payload. There is no configuration that turns
// it on globally, and every failure path in this file refuses rather than proceeds.
package replay

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/resolve"
)

// RefusalError explains why a replay was not permitted.
type RefusalError struct {
	Route  string
	Method string
	Reason string
}

func (e *RefusalError) Error() string {
	return fmt.Sprintf("replay refused for %s %s: %s", e.Method, e.Route, e.Reason)
}

// FindRoute locates the target route of an edge in the owning repo's manifest.
func FindRoute(repo resolve.Repo, edge manifest.ResolvedEdge) (manifest.Route, bool) {
	for _, r := range repo.Routes {
		if r.Pattern == edge.TargetRoute && strings.EqualFold(r.Method, edge.TargetMethod) {
			return r, true
		}
	}
	return manifest.Route{}, false
}

// Authorize decides whether a specific call may be re-issued.
//
// Tagging is payload-scoped rather than route-scoped because a route can be
// side-effect-free for one body and mutating for another. catalog-service's
// CatalogDetails is exactly this shape: it spawns SyncSeenItems when the body
// carries completed=true with a non-empty seen_ids, and does not otherwise.
// A route-level tag would authorize both.
//
// Every return path other than the final one is a refusal. A missing tag, a
// malformed tag, or a body that differs in any way from the tagged one all fail
// closed.
func Authorize(route manifest.Route, method string, body map[string]any) error {
	refuse := func(reason string) error {
		return &RefusalError{Route: route.Pattern, Method: method, Reason: reason}
	}

	tag := route.SafeToReplay
	if tag == nil {
		return refuse("route is not tagged safe-to-replay (no tag means not safe)")
	}
	if strings.TrimSpace(tag.Justification) == "" {
		return refuse("safe-to-replay tag has no justification, so it is treated as unreviewed")
	}
	if tag.AcknowledgedSideEffects == nil {
		return refuse("safe-to-replay tag does not declare acknowledged_side_effects; " +
			"an empty list must be written explicitly to assert there are none")
	}
	if !strings.EqualFold(route.Method, method) {
		return refuse(fmt.Sprintf("tag covers %s, not %s", route.Method, method))
	}
	if !bodiesEqual(tag.RequiredBody, body) {
		return refuse(fmt.Sprintf(
			"request body does not match the tagged payload; tag covers %v but this call sends %v",
			tag.RequiredBody, body))
	}
	return nil
}

// bodiesEqual compares a tagged payload against an actual one.
//
// Comparison is exact. A body that merely looks similar is not the body that was
// reviewed, and the difference may be precisely what activates a write path.
func bodiesEqual(want, got map[string]any) bool {
	if len(want) == 0 && len(got) == 0 {
		return true
	}
	return reflect.DeepEqual(normalize(want), normalize(got))
}

// normalize reconciles the two ways an equivalent value can reach this code: the
// extractor reads Go literals, while a live request body arrives via JSON decoding.
// Numbers and empty collections must compare equal across both.
func normalize(v any) any {
	switch value := v.(type) {
	case map[string]any:
		if len(value) == 0 {
			return map[string]any{}
		}
		out := make(map[string]any, len(value))
		for k, item := range value {
			out[k] = normalize(item)
		}
		return out
	case []any:
		if len(value) == 0 {
			return []any{}
		}
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = normalize(item)
		}
		return out
	case int:
		return float64(value)
	case int64:
		return float64(value)
	case float32:
		return float64(value)
	case nil:
		return nil
	}
	return v
}
