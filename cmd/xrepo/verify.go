package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/extract"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/index"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

// cmdVerify is the CI gate. It re-derives every manifest from source and fails if
// the committed ones differ, so a merged change to a route or an outbound call
// cannot leave the cross-repo index describing code that no longer exists.
func cmdVerify(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	registry := fs.String("workspace", "workspace.yaml", "path to workspace.yaml")
	requireEdges := fs.Int("require-edges", 0, "fail if fewer than this many cross-repo edges resolve")
	if err := fs.Parse(args); err != nil {
		return err
	}

	reg, err := index.LoadWorkspace(*registry)
	if err != nil {
		return err
	}

	var problems []string
	for _, entry := range reg.Repos {
		stale, err := verifyRepo(entry)
		if err != nil {
			return err
		}
		problems = append(problems, stale...)
	}

	idx, err := index.New(*registry)
	if err != nil {
		return err
	}
	edges := idx.Edges()
	fmt.Printf("resolved %d cross-repo edges\n", len(edges))
	if len(edges) < *requireEdges {
		problems = append(problems, fmt.Sprintf(
			"only %d cross-repo edges resolved, expected at least %d", len(edges), *requireEdges))
	}

	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintf(os.Stderr, "  %s\n", p)
		}
		return errors.New("manifests are out of date; run cmd/extract and cmd/syncconfig, then commit")
	}
	fmt.Println("all manifests up to date")
	return nil
}

// verifyRepo re-extracts one repo and reports what drifted.
func verifyRepo(entry index.RegistryEntry) ([]string, error) {
	parsed, err := extract.ParseRepo(entry.Name, entry.Path)
	if err != nil {
		return nil, fmt.Errorf("parsing %s: %w", entry.Name, err)
	}
	freshRoutes := extract.Routes(parsed)
	freshDeps := extract.Dependencies(parsed, freshRoutes)

	var problems []string

	var committedRoutes manifest.RoutesManifest
	if err := readJSONFile(filepath.Join(entry.Manifests, "routes.json"), &committedRoutes); err != nil {
		return nil, err
	}
	// Replay tags are hand-authored review decisions carried across regeneration,
	// so they are excluded from the comparison rather than treated as drift.
	same, err := equalJSON(stripTags(committedRoutes.Routes), stripTags(freshRoutes))
	if err != nil {
		return nil, err
	}
	if !same {
		problems = append(problems, fmt.Sprintf(
			"%s routes.json is stale (committed %d routes, source has %d)",
			entry.Name, len(committedRoutes.Routes), len(freshRoutes)))
	}

	var committedDeps manifest.DependenciesManifest
	if err := readJSONFile(filepath.Join(entry.Manifests, "dependencies.json"), &committedDeps); err != nil {
		return nil, err
	}
	same, err = equalJSON(committedDeps.Dependencies, freshDeps)
	if err != nil {
		return nil, err
	}
	if !same {
		problems = append(problems, fmt.Sprintf(
			"%s dependencies.json is stale (committed %d calls, source has %d)",
			entry.Name, len(committedDeps.Dependencies), len(freshDeps)))
	}

	// A replay tag whose route no longer exists is worse than stale: it is an
	// authorization for an endpoint nobody reviewed in its current form.
	problems = append(problems, orphanedTags(entry.Name, committedRoutes.Routes, freshRoutes)...)

	return problems, nil
}

// equalJSON compares two manifests through their serialized form.
//
// Direct struct comparison is wrong here: a committed manifest has been through
// JSON, where an omitempty slice decodes as nil, while a freshly extracted one
// holds an empty non-nil slice. Those are the same manifest and must compare equal.
func equalJSON(a, b any) (bool, error) {
	encodedA, err := json.Marshal(a)
	if err != nil {
		return false, fmt.Errorf("encoding committed manifest: %w", err)
	}
	encodedB, err := json.Marshal(b)
	if err != nil {
		return false, fmt.Errorf("encoding extracted manifest: %w", err)
	}
	return string(encodedA) == string(encodedB), nil
}

func stripTags(routes []manifest.Route) []manifest.Route {
	out := make([]manifest.Route, len(routes))
	copy(out, routes)
	for i := range out {
		out[i].SafeToReplay = nil
	}
	return out
}

func orphanedTags(repo string, committed, fresh []manifest.Route) []string {
	live := map[string]bool{}
	for _, r := range fresh {
		live[r.Method+" "+r.Pattern] = true
	}
	var out []string
	for _, r := range committed {
		if r.SafeToReplay == nil {
			continue
		}
		if !live[r.Method+" "+r.Pattern] {
			out = append(out, fmt.Sprintf(
				"%s has a safe-to-replay tag for %s %s, which no longer exists in source",
				repo, r.Method, r.Pattern))
		}
	}
	return out
}

func readJSONFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	return nil
}
