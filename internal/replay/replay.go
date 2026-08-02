package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/delegate"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/resolve"
)

// Verdicts a replay can reach.
const (
	FaultLocal      = "fault-is-local"
	FaultDownstream = "fault-is-downstream"
	// VerdictLocalOrTransient is returned when the downstream replays correctly
	// but the original failure has not been confirmed reproducible.
	//
	// One successful replay shows the downstream is healthy now. It cannot tell a
	// caller-side bug from a downstream fault that has since recovered, and those
	// call for opposite next actions, so the tool declines to pick.
	VerdictLocalOrTransient = "fault-is-local-or-transient"
	VerdictInconclusive     = "inconclusive"
	VerdictRefused          = "refused"
)

// Input is everything needed to re-issue one downstream call.
type Input struct {
	Ticket delegate.Ticket
	Edge   manifest.ResolvedEdge
	// TargetRepo supplies the route manifest that authorizes the replay.
	TargetRepo resolve.Repo
	// Body is the exact payload the original call sent.
	Body map[string]any
	// Headers carry the identity the original call used; a catalog response is
	// per-device, so replaying without them compares two different questions.
	Headers map[string]string
	// CompareField is a dot-path into the JSON response holding the value under
	// dispute (e.g. "item_count").
	CompareField string
	Timeout      time.Duration

	// OriginalFailureConfirmedPersistent states that the reported failure has been
	// observed to reproduce, rather than seen once.
	//
	// It defaults to false so an unqualified report is hedged: claiming a local
	// fault off a single healthy replay is the one wrong answer that reads as
	// authoritative, and it points debugging at code that is working.
	OriginalFailureConfirmedPersistent bool
}

// Result is the outcome of a replay attempt.
type Result struct {
	Verdict                 string   `json:"verdict"`
	Reason                  string   `json:"reason"`
	URL                     string   `json:"url,omitempty"`
	StatusCode              int      `json:"status_code,omitempty"`
	ReplayedValue           string   `json:"replayed_value,omitempty"`
	ExpectedValue           string   `json:"expected_value,omitempty"`
	ObservedValue           string   `json:"observed_value,omitempty"`
	ResponseBody            string   `json:"response_body,omitempty"`
	AcknowledgedSideEffects []string `json:"acknowledged_side_effects,omitempty"`
	// NextSteps says how to resolve a verdict the replay could not settle on its
	// own, so a hedge is actionable rather than merely non-committal.
	NextSteps []string `json:"next_steps,omitempty"`
	// Ticket is the input ticket with this attempt appended, ready to hand onward.
	Ticket delegate.Ticket `json:"ticket"`
}

// Doer is the HTTP surface a replay needs, so tests can supply a stub.
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Run authorizes and then performs a replay.
//
// Authorization happens before any network call is constructed: a refused replay
// must never reach the wire, not even as a request that is later discarded.
func Run(ctx context.Context, client Doer, in Input) (Result, error) {
	route, ok := FindRoute(in.TargetRepo, in.Edge)
	if !ok {
		return refusal(in, fmt.Sprintf("no route %s %s in %s's manifest",
			in.Edge.TargetMethod, in.Edge.TargetRoute, in.TargetRepo.Name)), nil
	}
	if err := Authorize(route, in.Edge.TargetMethod, in.Body); err != nil {
		return refusal(in, err.Error()), nil
	}

	url := in.Edge.NormalizedURL
	resp, body, err := issue(ctx, client, in, url)
	if err != nil {
		return Result{
			Verdict: VerdictInconclusive,
			Reason:  fmt.Sprintf("replay request failed: %v", err),
			URL:     url,
			Ticket:  in.Ticket,
		}, nil
	}

	result := Result{
		URL:                     url,
		StatusCode:              resp.StatusCode,
		ResponseBody:            truncate(body, 2048),
		ExpectedValue:           in.Ticket.ExpectedResult,
		ObservedValue:           in.Ticket.ActualResult,
		AcknowledgedSideEffects: route.SafeToReplay.AcknowledgedSideEffects,
		Ticket:                  in.Ticket,
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		result.Verdict = FaultDownstream
		result.Reason = fmt.Sprintf("downstream returned HTTP %d, so the caller could not have received a usable response", resp.StatusCode)
		return result, nil
	}

	replayed, found := extractField(body, in.CompareField)
	if !found {
		result.Verdict = VerdictInconclusive
		result.Reason = fmt.Sprintf("field %q not present in the downstream response; cannot compare", in.CompareField)
		return result, nil
	}
	result.ReplayedValue = replayed

	switch {
	case matches(replayed, in.Ticket.ExpectedResult):
		// The downstream is healthy now. Whether the caller mishandled a correct
		// response, or the downstream was briefly wrong and recovered, is not
		// decidable from this one request.
		if in.OriginalFailureConfirmedPersistent {
			result.Verdict = FaultLocal
			result.Reason = fmt.Sprintf(
				"downstream returned the expected %s=%q while the caller surfaced %q, and the failure is confirmed reproducible, so the response is being mishandled locally",
				in.CompareField, replayed, in.Ticket.ActualResult)
			break
		}
		result.Verdict = VerdictLocalOrTransient
		result.Reason = fmt.Sprintf(
			"downstream returned the expected %s=%q while the caller surfaced %q. That fits either a caller-side bug or a downstream fault that has since recovered; one replay cannot separate them, and the failure was not reported as reproducible",
			in.CompareField, replayed, in.Ticket.ActualResult)
		result.NextSteps = []string{
			"confirm whether the original failure still reproduces; if it does, re-run with the reproducible flag set to get a definitive local-fault verdict",
			"check the downstream's error rate and deploys around the time of the original failure to rule out a transient fault",
		}
	case matches(replayed, in.Ticket.ActualResult):
		result.Verdict = FaultDownstream
		result.Reason = fmt.Sprintf(
			"downstream itself returned %s=%q, which is the wrong value already observed; the caller reported it faithfully",
			in.CompareField, replayed)
	default:
		result.Verdict = VerdictInconclusive
		result.Reason = fmt.Sprintf(
			"downstream returned %s=%q, matching neither the expected %q nor the observed %q",
			in.CompareField, replayed, in.Ticket.ExpectedResult, in.Ticket.ActualResult)
	}
	return result, nil
}

func issue(ctx context.Context, client Doer, in Input, url string) (*http.Response, []byte, error) {
	timeout := in.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var reader io.Reader
	if len(in.Body) > 0 {
		encoded, err := json.Marshal(in.Body)
		if err != nil {
			return nil, nil, fmt.Errorf("encoding replay body: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, strings.ToUpper(in.Edge.TargetMethod), url, reader)
	if err != nil {
		return nil, nil, fmt.Errorf("building replay request: %w", err)
	}
	if len(in.Body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range in.Headers {
		req.Header.Set(k, v)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, nil, fmt.Errorf("reading replay response: %w", err)
	}
	return resp, body, nil
}

func refusal(in Input, reason string) Result {
	return Result{Verdict: VerdictRefused, Reason: reason, Ticket: in.Ticket}
}

// extractField walks a dot-separated path into a decoded JSON document.
func extractField(body []byte, path string) (string, bool) {
	if strings.TrimSpace(path) == "" {
		return "", false
	}
	var doc any
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", false
	}
	current := doc
	for _, segment := range strings.Split(path, ".") {
		obj, ok := current.(map[string]any)
		if !ok {
			return "", false
		}
		current, ok = obj[segment]
		if !ok {
			return "", false
		}
	}
	return scalarString(current)
}

func scalarString(v any) (string, bool) {
	switch value := v.(type) {
	case string:
		return value, true
	case bool:
		return strconv.FormatBool(value), true
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64), true
	case nil:
		return "", false
	}
	encoded, err := json.Marshal(v)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

func matches(a, b string) bool {
	return strings.TrimSpace(a) == strings.TrimSpace(b) && strings.TrimSpace(a) != ""
}

func truncate(b []byte, n int) string {
	if len(b) <= n {
		return string(b)
	}
	return string(b[:n]) + "…"
}
