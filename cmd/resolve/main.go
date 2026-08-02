// Command resolve substitutes config values into every repo's raw URL expressions
// and matches the results against other repos' registered routes.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/index"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/resolve"
)

func main() {
	registry := flag.String("workspace", "workspace.yaml", "path to workspace.yaml")
	out := flag.String("out", "edges.json", "path to write resolved edges")
	flag.Parse()

	if err := run(*registry, *out); err != nil {
		fmt.Fprintf(os.Stderr, "resolve: %v\n", err)
		os.Exit(1)
	}
}

func run(registryPath, outPath string) error {
	reg, err := index.LoadWorkspace(registryPath)
	if err != nil {
		return err
	}
	repos, err := index.LoadRepos(reg)
	if err != nil {
		return err
	}

	edges := resolve.Resolve(repos)

	data, err := json.MarshalIndent(map[string]any{"edges": edges}, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding edges: %w", err)
	}
	if err := os.WriteFile(outPath, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", outPath, err)
	}

	fmt.Printf("resolved %d cross-repo edges\n", len(edges))
	for _, e := range edges {
		fmt.Printf("  %s %s:%d (%s)\n      -> %s %s %s [%s]\n",
			e.SourceRepo, e.SourceCallSite.File, e.SourceCallSite.Line, e.SourceFunction,
			e.TargetRepo, e.TargetMethod, e.TargetRoute, e.Confidence)
	}
	return nil
}
