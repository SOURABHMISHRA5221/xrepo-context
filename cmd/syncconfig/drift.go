package main

import (
	"fmt"
	"sort"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// equalConfig compares the derived fields only. ExtraBaseURLs is carried over
// verbatim, so it can never differ and is not part of the drift signal.
func equalConfig(a, b manifest.ConfigMap) bool {
	if a.Repo != b.Repo || len(a.Values) != len(b.Values) || len(a.BaseURLs) != len(b.BaseURLs) {
		return false
	}
	for k, v := range b.Values {
		if a.Values[k] != v {
			return false
		}
	}
	for i := range b.BaseURLs {
		if a.BaseURLs[i] != b.BaseURLs[i] {
			return false
		}
	}
	return true
}

// reportDrift prints what changed, so a CI failure says which value moved rather
// than only that something did.
func reportDrift(existing, derived manifest.ConfigMap) {
	for _, key := range sortedKeys(derived.Values) {
		was, had := existing.Values[key]
		now := derived.Values[key]
		switch {
		case !had:
			fmt.Printf("    + %s = %s\n", key, now)
		case was != now:
			fmt.Printf("    ~ %s: %s -> %s\n", key, was, now)
		}
	}
	for _, key := range sortedKeys(existing.Values) {
		if _, still := derived.Values[key]; !still {
			fmt.Printf("    - %s (no longer in the repo's config)\n", key)
		}
	}

	if !equalStrings(existing.BaseURLs, derived.BaseURLs) {
		fmt.Printf("    ~ base_urls: %v -> %v\n", existing.BaseURLs, derived.BaseURLs)
	}
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
