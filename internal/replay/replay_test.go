package replay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/delegate"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/resolve"
)

// catalogBody is the exact payload orders-service's fetchFeaturedFromCatalogAPI sends.
func catalogBody() map[string]any {
	return map[string]any{"include_archived": false, "seen_ids": []any{}}
}

func taggedRoute() manifest.Route {
	return manifest.Route{
		Method:        "POST",
		Pattern:       "/:tenant/v1/catalog/:catalog_id",
		HandlerSymbol: "routes.CatalogDetails",
		SafeToReplay: &manifest.ReplayTag{
			RequiredBody:            catalogBody(),
			AcknowledgedSideEffects: []string{"RefreshCatalogCache cache refresh"},
			Justification:           "SyncSeenItems is unreachable for include_archived=false with an empty seen_ids.",
		},
	}
}

func TestAuthorize(t *testing.T) {
	noJustification := taggedRoute()
	noJustification.SafeToReplay = &manifest.ReplayTag{
		RequiredBody:            catalogBody(),
		AcknowledgedSideEffects: []string{},
		Justification:           "   ",
	}

	undeclaredSideEffects := taggedRoute()
	undeclaredSideEffects.SafeToReplay = &manifest.ReplayTag{
		RequiredBody:  catalogBody(),
		Justification: "looks fine",
	}

	tests := []struct {
		name       string
		route      manifest.Route
		method     string
		body       map[string]any
		wantAllow  bool
		wantReason string
	}{
		{
			name:      "tagged route with the exact tagged payload is allowed",
			route:     taggedRoute(),
			method:    "POST",
			body:      catalogBody(),
			wantAllow: true,
		},
		{
			name:       "untagged route is refused",
			route:      manifest.Route{Method: "POST", Pattern: "/:tenant/v1/catalog/:catalog_id"},
			method:     "POST",
			body:       catalogBody(),
			wantReason: "not tagged safe-to-replay",
		},
		{
			name:   "the write-triggering payload is refused on the same route",
			route:  taggedRoute(),
			method: "POST",
			// include_archived=true with a non-empty list is exactly what reaches
			// model.SyncSeenItems in catalog-service.
			body:       map[string]any{"include_archived": true, "seen_ids": []any{"item-1"}},
			wantReason: "body does not match the tagged payload",
		},
		{
			name:       "extra field in the payload is refused",
			route:      taggedRoute(),
			method:     "POST",
			body:       map[string]any{"include_archived": false, "seen_ids": []any{}, "force": true},
			wantReason: "body does not match the tagged payload",
		},
		{
			name:       "tag without justification is refused",
			route:      noJustification,
			method:     "POST",
			body:       catalogBody(),
			wantReason: "no justification",
		},
		{
			name:       "tag that omits acknowledged_side_effects is refused",
			route:      undeclaredSideEffects,
			method:     "POST",
			body:       catalogBody(),
			wantReason: "acknowledged_side_effects",
		},
		{
			name:       "method mismatch is refused",
			route:      taggedRoute(),
			method:     "DELETE",
			body:       catalogBody(),
			wantReason: "tag covers POST, not DELETE",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := Authorize(tc.route, tc.method, tc.body)
			if tc.wantAllow {
				if err != nil {
					t.Fatalf("expected authorization, got refusal: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected refusal, got authorization")
			}
			if !strings.Contains(err.Error(), tc.wantReason) {
				t.Errorf("refusal %q does not mention %q", err.Error(), tc.wantReason)
			}
		})
	}
}

// TestAuthorizeIntegerBodyEquivalence covers the two encodings an equivalent body
// arrives in: Go literals from the extractor and JSON numbers from a live request.
func TestAuthorizeIntegerBodyEquivalence(t *testing.T) {
	route := taggedRoute()
	route.SafeToReplay.RequiredBody = map[string]any{"limit": 10}

	if err := Authorize(route, "POST", map[string]any{"limit": float64(10)}); err != nil {
		t.Fatalf("int and float64 encodings of the same body should match: %v", err)
	}
}

// harness builds an Input pointed at a stub downstream service.
func harness(t *testing.T, serverURL string, expected, observed string) Input {
	t.Helper()
	edge := manifest.ResolvedEdge{
		SourceRepo:     "orders-service",
		SourceFunction: "fetchFeaturedFromCatalogAPI",
		TargetRepo:     "catalog-service",
		TargetRoute:    "/:tenant/v1/catalog/:catalog_id",
		TargetMethod:   "POST",
		TargetHandler:  "routes.CatalogDetails",
		NormalizedURL:  serverURL + "/en/v1/catalog/featured",
		Confidence:     manifest.ConfidenceConfigResolved,
	}
	return Input{
		Ticket: delegate.Ticket{
			OriginalQuery:  "why is the catalog data on OrderSummary wrong",
			ExpectedResult: expected,
			ActualResult:   observed,
		},
		Edge:         edge,
		TargetRepo:   resolve.Repo{Name: "catalog-service", Routes: []manifest.Route{taggedRoute()}},
		Body:         catalogBody(),
		CompareField: "item_count",
	}
}

// TestFaultIsolation is success criterion 2: the replay must tell a bug in
// catalog-service's handler apart from a bug in orders-service's parsing of a correct
// response. Both directions are asserted, since a tool that always answers
// "downstream" would pass a one-sided test.
func TestFaultIsolation(t *testing.T) {
	tests := []struct {
		name        string
		downstream  string
		expected    string
		observed    string
		persistent  bool
		wantVerdict string
	}{
		{
			// Bug deliberately in catalog-service: the handler itself computes 0.
			name:        "downstream returns the wrong value that was observed",
			downstream:  `{"item_count": 0, "read": false}`,
			expected:    "7",
			observed:    "0",
			wantVerdict: FaultDownstream,
		},
		{
			// Bug deliberately in orders-service: downstream is correct, the caller
			// mangled it while parsing. A deliberately introduced bug reproduces
			// every time, which is what licenses the definitive verdict here.
			name:        "downstream returns the expected value the caller failed to surface",
			downstream:  `{"item_count": 7, "read": true}`,
			expected:    "7",
			observed:    "0",
			persistent:  true,
			wantVerdict: FaultLocal,
		},
		{
			name:        "downstream returns a third value",
			downstream:  `{"item_count": 3}`,
			expected:    "7",
			observed:    "0",
			wantVerdict: VerdictInconclusive,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.downstream))
			}))
			defer srv.Close()

			in := harness(t, srv.URL, tc.expected, tc.observed)
			in.OriginalFailureConfirmedPersistent = tc.persistent

			got, err := Run(context.Background(), srv.Client(), in)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got.Verdict != tc.wantVerdict {
				t.Errorf("verdict = %q, want %q (reason: %s)", got.Verdict, tc.wantVerdict, got.Reason)
			}
		})
	}
}

func TestDownstreamErrorStatusIsDownstreamFault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	got, err := Run(context.Background(), srv.Client(), harness(t, srv.URL, "7", "0"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got.Verdict != FaultDownstream {
		t.Errorf("verdict = %q, want %q", got.Verdict, FaultDownstream)
	}
}

// TestRefusedReplayNeverReachesTheNetwork is the fail-closed guarantee: an
// unauthorized replay must not issue a request at all, not merely discard one.
func TestRefusedReplayNeverReachesTheNetwork(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	in := harness(t, srv.URL, "7", "0")
	in.TargetRepo.Routes[0].SafeToReplay = nil // untagged

	got, err := Run(context.Background(), srv.Client(), in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got.Verdict != VerdictRefused {
		t.Fatalf("verdict = %q, want %q", got.Verdict, VerdictRefused)
	}
	if called {
		t.Error("refused replay still issued an HTTP request")
	}
}

// TestMutatingPayloadNeverReachesTheNetwork guards the specific write path this
// pilot must not trigger.
func TestMutatingPayloadNeverReachesTheNetwork(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	in := harness(t, srv.URL, "7", "0")
	in.Body = map[string]any{"include_archived": true, "seen_ids": []any{"item-1"}}

	got, _ := Run(context.Background(), srv.Client(), in)
	if got.Verdict != VerdictRefused {
		t.Fatalf("verdict = %q, want %q", got.Verdict, VerdictRefused)
	}
	if called {
		t.Error("replay with a write-triggering payload reached the network")
	}
}

func TestFindRouteMiss(t *testing.T) {
	repo := resolve.Repo{Name: "catalog-service", Routes: []manifest.Route{taggedRoute()}}

	if _, ok := FindRoute(repo, manifest.ResolvedEdge{
		TargetRoute: "/:tenant/v1/catalog/:catalog_id", TargetMethod: "DELETE",
	}); ok {
		t.Error("a verb with no registered route should not resolve")
	}
	if _, ok := FindRoute(repo, manifest.ResolvedEdge{
		TargetRoute: "/v1/unknown", TargetMethod: "POST",
	}); ok {
		t.Error("an unregistered pattern should not resolve")
	}
}

// TestUnknownRouteIsRefusedNotReplayed keeps an edge whose target is absent from
// the manifest on the fail-closed path.
func TestUnknownRouteIsRefusedNotReplayed(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	}))
	defer srv.Close()

	in := harness(t, srv.URL, "7", "0")
	in.Edge.TargetRoute = "/v1/not-in-the-manifest"

	got, _ := Run(context.Background(), srv.Client(), in)
	if got.Verdict != VerdictRefused {
		t.Fatalf("verdict = %q, want %q", got.Verdict, VerdictRefused)
	}
	if called {
		t.Error("an unknown route still reached the network")
	}
}

func TestCompareFieldExtraction(t *testing.T) {
	tests := []struct {
		name        string
		response    string
		field       string
		wantVerdict string
	}{
		{
			name:        "nested dot path",
			response:    `{"catalog": {"current": 7}}`,
			field:       "catalog.current",
			wantVerdict: FaultLocal,
		},
		{
			name:        "boolean field",
			response:    `{"read": true}`,
			field:       "read",
			wantVerdict: FaultLocal,
		},
		{
			name:        "missing field is inconclusive, not a guess",
			response:    `{"other": 1}`,
			field:       "item_count",
			wantVerdict: VerdictInconclusive,
		},
		{
			name:        "empty compare field is inconclusive",
			response:    `{"item_count": 7}`,
			field:       "",
			wantVerdict: VerdictInconclusive,
		},
		{
			name:        "non-JSON response is inconclusive",
			response:    `<html>gateway timeout</html>`,
			field:       "item_count",
			wantVerdict: VerdictInconclusive,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.response))
			}))
			defer srv.Close()

			expected := "7"
			if tc.field == "read" {
				expected = "true"
			}
			in := harness(t, srv.URL, expected, "0")
			in.CompareField = tc.field
			// This test exercises field extraction, not the reproducibility
			// hedge, so it asserts against the confirmed-reproducible path.
			in.OriginalFailureConfirmedPersistent = true

			got, err := Run(context.Background(), srv.Client(), in)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got.Verdict != tc.wantVerdict {
				t.Errorf("verdict = %q, want %q (reason: %s)", got.Verdict, tc.wantVerdict, got.Reason)
			}
		})
	}
}

// TestUnreachableDownstreamIsInconclusive: a replay that cannot connect says so,
// rather than blaming either side.
func TestUnreachableDownstreamIsInconclusive(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // nothing is listening now

	in := harness(t, url, "7", "0")
	got, err := Run(context.Background(), &http.Client{}, in)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got.Verdict != VerdictInconclusive {
		t.Errorf("verdict = %q, want %q", got.Verdict, VerdictInconclusive)
	}
}

func TestLargeResponseBodyIsTruncated(t *testing.T) {
	big := `{"item_count": 7, "pad": "` + strings.Repeat("x", 5000) + `"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(big))
	}))
	defer srv.Close()

	got, err := Run(context.Background(), srv.Client(), harness(t, srv.URL, "7", "0"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(got.ResponseBody) > 2100 {
		t.Errorf("response body not truncated: %d bytes", len(got.ResponseBody))
	}
}

// A single successful replay proves the downstream is healthy *now*. It cannot
// distinguish a caller-side bug from a downstream fault that has since recovered,
// and asserting the former sends someone to debug correct code while the real
// intermittent fault stays live.
//
// The tool therefore hedges by default and only states "fault is local" when the
// caller confirms the original failure is reproducible.
func TestTransientFailureIsNotReportedAsLocalFault(t *testing.T) {
	tests := []struct {
		name        string
		persistent  bool
		downstream  string
		wantVerdict string
	}{
		{
			name:        "unconfirmed reproducibility hedges",
			persistent:  false,
			downstream:  `{"item_count": 7}`,
			wantVerdict: VerdictLocalOrTransient,
		},
		{
			name:        "confirmed reproducible failure allows the confident verdict",
			persistent:  true,
			downstream:  `{"item_count": 7}`,
			wantVerdict: FaultLocal,
		},
		{
			// Reproducibility is irrelevant when the downstream still returns the
			// wrong value: that is direct evidence, not an inference.
			name:        "downstream fault needs no reproducibility claim",
			persistent:  false,
			downstream:  `{"item_count": 0}`,
			wantVerdict: FaultDownstream,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.downstream))
			}))
			defer srv.Close()

			in := harness(t, srv.URL, "7", "0")
			in.OriginalFailureConfirmedPersistent = tc.persistent

			got, err := Run(context.Background(), srv.Client(), in)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if got.Verdict != tc.wantVerdict {
				t.Errorf("verdict = %q, want %q (reason: %s)", got.Verdict, tc.wantVerdict, got.Reason)
			}
		})
	}
}

// TestHedgedVerdictNamesBothHypotheses: a hedge is only useful if it says what the
// alternative is, otherwise the reader defaults to the first explanation anyway.
func TestHedgedVerdictNamesBothHypotheses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"item_count": 7}`))
	}))
	defer srv.Close()

	got, err := Run(context.Background(), srv.Client(), harness(t, srv.URL, "7", "0"))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	for _, want := range []string{"recovered", "reproducible"} {
		if !strings.Contains(got.Reason, want) {
			t.Errorf("hedged reason %q does not mention %q", got.Reason, want)
		}
	}
	if len(got.NextSteps) == 0 {
		t.Error("a hedged verdict should say how to resolve the ambiguity")
	}
}
