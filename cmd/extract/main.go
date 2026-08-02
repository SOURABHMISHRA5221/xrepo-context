// Command extract builds a repository's routes.json and dependencies.json by
// parsing its Go source.
//
// Extraction is AST-based rather than pattern-based. An outbound call's URL is
// frequently not a literal anywhere in the file: it is a config field joined to a
// constant through a helper, and recovering the expression it actually denotes
// needs the syntax tree, not a regular expression.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/extract"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
)

func main() {
	name := flag.String("name", "", "repository name (required)")
	root := flag.String("root", "", "path to repository root (required)")
	out := flag.String("out", "", "directory to write manifests into (required)")
	flag.Parse()

	if *name == "" || *root == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}

	if err := run(*name, *root, *out); err != nil {
		fmt.Fprintf(os.Stderr, "extract: %v\n", err)
		os.Exit(1)
	}
}

func run(name, root, out string) error {
	repo, err := extract.ParseRepo(name, root)
	if err != nil {
		return fmt.Errorf("parsing %s: %w", root, err)
	}

	routes := extract.Routes(repo)
	deps := extract.Dependencies(repo, routes)

	if err := os.MkdirAll(out, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", out, err)
	}

	// Existing safe-to-replay tags are preserved: they are hand-authored review
	// decisions, and regenerating a manifest must never silently clear them.
	routes = carryOverReplayTags(filepath.Join(out, "routes.json"), routes)

	if err := writeJSON(filepath.Join(out, "routes.json"),
		manifest.RoutesManifest{Repo: name, Routes: routes}); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(out, "dependencies.json"),
		manifest.DependenciesManifest{Repo: name, Dependencies: deps}); err != nil {
		return err
	}

	fmt.Printf("%s: %d routes, %d outbound calls (%d reachable from a handler)\n",
		name, len(routes), len(deps), countReachable(deps))
	return nil
}

func countReachable(deps []manifest.Dependency) int {
	n := 0
	for _, d := range deps {
		if d.ReachableFromEntryPoint {
			n++
		}
	}
	return n
}

// carryOverReplayTags re-applies hand-authored replay tags from a previous manifest,
// keyed on method+pattern so moving a handler between files does not drop the tag.
func carryOverReplayTags(path string, routes []manifest.Route) []manifest.Route {
	data, err := os.ReadFile(path)
	if err != nil {
		return routes
	}
	var prev manifest.RoutesManifest
	if err := json.Unmarshal(data, &prev); err != nil {
		return routes
	}
	tags := map[string]*manifest.ReplayTag{}
	for _, r := range prev.Routes {
		if r.SafeToReplay != nil {
			tags[r.Method+" "+r.Pattern] = r.SafeToReplay
		}
	}

	out := make([]manifest.Route, len(routes))
	copy(out, routes)
	for i := range out {
		if tag, ok := tags[out[i].Method+" "+out[i].Pattern]; ok {
			out[i].SafeToReplay = tag
		}
	}
	return out
}

func writeJSON(path string, v any) error {
	// HTML escaping is disabled deliberately. These manifests are committed and
	// diffed by humans; encoding "<inline>" as "<inline>" makes review
	// harder and means a file written by any other tool differs from one written
	// here, showing up as spurious drift.
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return fmt.Errorf("encoding %s: %w", path, err)
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}
