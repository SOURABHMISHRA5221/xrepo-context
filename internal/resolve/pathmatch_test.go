package resolve

import "testing"

func TestMatchPath(t *testing.T) {
	tests := []struct {
		name     string
		pattern  string
		concrete string
		want     bool
		bindings map[string]string
	}{
		{
			// The pilot's central case: every variable segment must bind.
			name:     "parameterized route matches the dynamically built path",
			pattern:  "/:tenant/v1/catalog/:catalog_id",
			concrete: "/en/v1/catalog/featured",
			want:     true,
			bindings: map[string]string{":tenant": "en", ":catalog_id": "featured"},
		},
		{
			name:     "literal mismatch in a fixed segment fails",
			pattern:  "/:tenant/v1/catalog/:catalog_id",
			concrete: "/en/v2/catalog/featured",
			want:     false,
		},
		{
			name:     "extra trailing segment fails",
			pattern:  "/:tenant/v1/catalog/:catalog_id",
			concrete: "/en/v1/catalog/featured/state",
			want:     false,
		},
		{
			name:     "missing segment fails",
			pattern:  "/:tenant/v1/catalog/:catalog_id",
			concrete: "/en/v1/catalog",
			want:     false,
		},
		{
			name:     "query string is ignored",
			pattern:  "/:tenant/v1/catalog/:catalog_id",
			concrete: "/en/v1/catalog/featured?filter=all&feature=space",
			want:     true,
			bindings: map[string]string{":tenant": "en", ":catalog_id": "featured"},
		},
		{
			name:     "fully literal route matches itself",
			pattern:  "/v1/card/leaderboard",
			concrete: "/v1/card/leaderboard",
			want:     true,
		},
		{
			name:     "brace parameter syntax is supported",
			pattern:  "/{tenant}/v1/catalog/{catalog_id}",
			concrete: "/en/v1/catalog/featured",
			want:     true,
			bindings: map[string]string{":tenant": "en", ":catalog_id": "featured"},
		},
		{
			name:     "an unresolved runtime segment matches a literal",
			pattern:  "/v1/toggle/spaces",
			concrete: "/v1/toggle/" + unknownSegment,
			want:     true,
		},
		{
			name:     "repeated and trailing separators are ignored",
			pattern:  "/:tenant/v1/catalog/:catalog_id",
			concrete: "//en//v1/catalog/featured/",
			want:     true,
			bindings: map[string]string{":tenant": "en", ":catalog_id": "featured"},
		},
		{
			name:     "deeper route does not match a shorter path",
			pattern:  "/:tenant/v1/catalog/:catalog_id/feature/:feature_id/card/:card_string",
			concrete: "/en/v1/catalog/featured",
			want:     false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bindings, ok := MatchPath(tc.pattern, tc.concrete)
			if ok != tc.want {
				t.Fatalf("MatchPath(%q, %q) = %v, want %v", tc.pattern, tc.concrete, ok, tc.want)
			}
			for param, want := range tc.bindings {
				if got := bindings[param]; got != want {
					t.Errorf("binding %s = %q, want %q", param, got, want)
				}
			}
		})
	}
}

// TestSpecificityPrefersLiteralRoutes guards route selection when a concrete path
// satisfies more than one registered pattern.
func TestSpecificityPrefersLiteralRoutes(t *testing.T) {
	literal := Specificity("/v1/card/leaderboard")
	parameterized := Specificity("/:tenant/v1/catalog/:catalog_id")
	if literal <= parameterized {
		t.Errorf("literal specificity %d should exceed parameterized %d", literal, parameterized)
	}
}

func TestStripBase(t *testing.T) {
	tests := []struct {
		name     string
		url      string
		bases    []string
		wantPath string
		wantOK   bool
	}{
		{
			name:     "internal address matches",
			url:      "http://10.0.0.10/en/v1/catalog/featured",
			bases:    []string{"http://10.0.0.10/", "https://catalog.example.com/"},
			wantPath: "/en/v1/catalog/featured",
			wantOK:   true,
		},
		{
			// The in-code fallback in catalogFeaturedURL uses the public host, so
			// both aliases must resolve to the same repo.
			name:     "public hostname alias matches the same repo",
			url:      "https://catalog.example.com/en/v1/catalog/featured",
			bases:    []string{"http://10.0.0.10/", "https://catalog.example.com/"},
			wantPath: "/en/v1/catalog/featured",
			wantOK:   true,
		},
		{
			name:   "different host does not match",
			url:    "http://10.0.0.70/en/v1/toggle/spaces",
			bases:  []string{"http://10.0.0.10/"},
			wantOK: false,
		},
		{
			name:   "same host on a different port does not match",
			url:    "http://10.0.0.10:9090/en/v1/catalog/featured",
			bases:  []string{"http://10.0.0.10/"},
			wantOK: false,
		},
		{
			name:     "in-cluster address with a port matches",
			url:      "http://orders-service-production.production.svc.cluster.local:8080/en/v2/orders/ack",
			bases:    []string{"http://orders-service-production.production.svc.cluster.local:8080/"},
			wantPath: "/en/v2/orders/ack",
			wantOK:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path, ok := StripBase(tc.url, tc.bases)
			if ok != tc.wantOK {
				t.Fatalf("StripBase ok = %v, want %v", ok, tc.wantOK)
			}
			if ok && path != tc.wantPath {
				t.Errorf("path = %q, want %q", path, tc.wantPath)
			}
		})
	}
}

func TestMethodsMatch(t *testing.T) {
	tests := []struct {
		call, route string
		want        bool
	}{
		{"POST", "POST", true},
		{"post", "POST", true},
		{"GET", "POST", false},
		{"GET", "ANY", true},
		{"", "POST", false}, // an unknown caller verb must not match anything
	}
	for _, tc := range tests {
		if got := MethodsMatch(tc.call, tc.route); got != tc.want {
			t.Errorf("MethodsMatch(%q, %q) = %v, want %v", tc.call, tc.route, got, tc.want)
		}
	}
}
