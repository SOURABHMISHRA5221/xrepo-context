// Command syncconfig regenerates every registered repo's config-map.yaml from
// the repo's own TOML config and its Kubernetes Service manifests.
//
// This removes the layer's largest hand-maintenance risk: a config map retyped by
// hand goes stale silently, and a stale base URL makes a real cross-repo call look
// like no dependency at all.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/configsync"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/index"
)

func main() {
	registry := flag.String("workspace", "workspace.yaml", "path to workspace.yaml")
	check := flag.Bool("check", false, "report drift without writing; non-zero exit if any file would change")
	flag.Parse()

	if err := run(*registry, *check); err != nil {
		fmt.Fprintf(os.Stderr, "syncconfig: %v\n", err)
		os.Exit(1)
	}
}

func run(registryPath string, check bool) error {
	reg, err := index.LoadWorkspace(registryPath)
	if err != nil {
		return err
	}

	drifted := 0
	for _, entry := range reg.Repos {
		if entry.ConfigFile == "" {
			fmt.Printf("%s: no config_file registered, skipping\n", entry.Name)
			continue
		}
		path := filepath.Join(entry.Manifests, "config-map.yaml")

		existing, err := configsync.Load(path)
		if err != nil {
			return err
		}
		derived, err := configsync.Derive(configsync.Sources{
			Repo:         entry.Name,
			ConfigFile:   entry.ConfigFile,
			RepoRoot:     entry.Path,
			K8sManifests: entry.K8sManifests,
			Namespace:    entry.Namespace,
		}, existing)
		if err != nil {
			return err
		}

		changed := !equalConfig(existing, derived)
		if changed {
			drifted++
		}

		switch {
		case check && changed:
			fmt.Printf("%s: DRIFT\n", entry.Name)
			reportDrift(existing, derived)
		case check:
			fmt.Printf("%s: up to date\n", entry.Name)
		default:
			if err := configsync.Render(path, derived); err != nil {
				return err
			}
			fmt.Printf("%s: %d service URLs, %d derived base URLs, %d hand-maintained aliases\n",
				entry.Name, len(derived.Values), len(derived.BaseURLs), len(derived.ExtraBaseURLs))
		}
	}

	if check && drifted > 0 {
		return fmt.Errorf("%d config map(s) out of date; run 'go run ./cmd/syncconfig'", drifted)
	}
	return nil
}
