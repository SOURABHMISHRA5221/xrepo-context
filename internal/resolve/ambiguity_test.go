package resolve

import (
	"testing"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// repo is a terse constructor for synthetic topologies.
func repo(name string, bases []string, routes []manifest.Route, deps []manifest.Dependency, values map[string]string) Repo {
	if values == nil {
		values = map[string]string{}
	}
	return Repo{
		Name:      name,
		Routes:    routes,
		DependsOn: deps,
		Config:    manifest.ConfigMap{Repo: name, BaseURLs: bases, Values: values},
	}
}

func route(method, pattern string) manifest.Route {
	return manifest.Route{Method: method, Pattern: pattern, HandlerSymbol: "routes.H", File: "main.go", Line: 1}
}

func dep(fn, expr, method string) manifest.Dependency {
	return manifest.Dependency{
		CallSite:           manifest.CallSite{File: "model/x.go", Line: 10},
		Method:             method,
		RawURLExpression:   expr,
		ContainingFunction: fn,
	}
}

// TestSimilarBaseURLsResolveToTheCorrectTarget is the negative test for alias
// collision. Config resolution now draws on three sources per repo (k8s Service
// DNS, the repo's TOML, and hand-maintained aliases), so near-identical bases are
// increasingly likely and matching the wrong one is silent.
func TestSimilarBaseURLsResolveToTheCorrectTarget(t *testing.T) {
	tests := []struct {
		name       string
		callerURL  string
		wantTarget string
	}{
		{
			// Same host, different port: two services on one node.
			name:       "port distinguishes two services on the same host",
			callerURL:  `"http://10.0.0.10:8081/" + "v1/thing"`,
			wantTarget: "svc-b",
		},
		{
			name:       "default port goes to the other service",
			callerURL:  `"http://10.0.0.10/" + "v1/thing"`,
			wantTarget: "svc-a",
		},
		{
			// A hostname that is a prefix of another must not match it.
			name:       "prefix hostname does not match the longer one",
			callerURL:  `"http://card.internal/" + "v1/thing"`,
			wantTarget: "svc-c",
		},
		{
			name:       "longer hostname resolves to its own service",
			callerURL:  `"http://card.internal.prod/" + "v1/thing"`,
			wantTarget: "svc-d",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			repos := []Repo{
				repo("caller", []string{"http://caller/"}, nil,
					[]manifest.Dependency{dep("callOut", tc.callerURL, "GET")}, nil),
				repo("svc-a", []string{"http://10.0.0.10/"}, []manifest.Route{route("GET", "/v1/thing")}, nil, nil),
				repo("svc-b", []string{"http://10.0.0.10:8081/"}, []manifest.Route{route("GET", "/v1/thing")}, nil, nil),
				repo("svc-c", []string{"http://card.internal/"}, []manifest.Route{route("GET", "/v1/thing")}, nil, nil),
				repo("svc-d", []string{"http://card.internal.prod/"}, []manifest.Route{route("GET", "/v1/thing")}, nil, nil),
			}

			edges := Resolve(repos)
			if len(edges) != 1 {
				t.Fatalf("expected exactly 1 edge, got %d: %+v", len(edges), edges)
			}
			if edges[0].TargetRepo != tc.wantTarget {
				t.Errorf("target = %q, want %q", edges[0].TargetRepo, tc.wantTarget)
			}
		})
	}
}

// TestOverlappingAliasesAreReportedNotSilentlyDuplicated covers the case two repos
// claim the same address — a copy-paste in extra_base_urls, or a service renamed
// while an old alias lingers.
//
// Emitting an edge to each is the dangerous outcome: an agent would be told two
// different repos own the same call, and would investigate the wrong one half the
// time with no signal that the answer was a coin flip.
func TestOverlappingAliasesAreReportedNotSilentlyDuplicated(t *testing.T) {
	repos := []Repo{
		repo("caller", []string{"http://caller/"}, nil,
			[]manifest.Dependency{dep("callOut", `"http://shared.internal/" + "v1/thing"`, "GET")}, nil),
		repo("svc-a", []string{"http://shared.internal/"}, []manifest.Route{route("GET", "/v1/thing")}, nil, nil),
		repo("svc-b", []string{"http://shared.internal/"}, []manifest.Route{route("GET", "/v1/thing")}, nil, nil),
	}

	edges := Resolve(repos)

	if len(edges) != 1 {
		t.Fatalf("an ambiguous address produced %d edges, want exactly 1 flagged edge: %+v", len(edges), edges)
	}
	if edges[0].Confidence != manifest.ConfidenceAmbiguous {
		t.Errorf("confidence = %q, want %q", edges[0].Confidence, manifest.ConfidenceAmbiguous)
	}
	if len(edges[0].AmbiguousWith) == 0 {
		t.Error("an ambiguous edge must name the other candidate repos")
	}
}

// TestUnknownSegmentDoesNotOverMatch: a runtime-valued segment matches any single
// segment by design, but it must not let a path match a route of a different shape.
func TestUnknownSegmentDoesNotOverMatch(t *testing.T) {
	repos := []Repo{
		repo("caller", []string{"http://caller/"}, nil,
			[]manifest.Dependency{dep("callOut", `"http://svc/" + "v1/" + tenant + "/thing"`, "GET")}, nil),
		repo("svc", []string{"http://svc/"}, []manifest.Route{
			route("GET", "/v1/:tenant/thing"),
			route("GET", "/v1/:tenant/thing/extra"),
		}, nil, nil),
	}

	edges := Resolve(repos)
	if len(edges) != 1 {
		t.Fatalf("expected 1 edge, got %d: %+v", len(edges), edges)
	}
	if edges[0].TargetRoute != "/v1/:tenant/thing" {
		t.Errorf("target route = %q, want /v1/:tenant/thing", edges[0].TargetRoute)
	}
}
