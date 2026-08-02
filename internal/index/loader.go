// Package index aggregates every registered repo's static manifests into one
// combined, in-memory lookup table.
//
// The index is refreshed only when a repo's manifests change on disk. It is never
// consulted per live request: it answers questions about code structure, not about
// traffic.
package index

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/resolve"
)

// RegistryEntry describes where one repo's source, manifests, and config sources
// live. The last three let cmd/syncconfig derive the config map instead of it
// being maintained by hand.
type RegistryEntry struct {
	Name      string `yaml:"name"`
	Path      string `yaml:"path"`
	Manifests string `yaml:"manifests"`
	// ConfigFile is the repo's TOML config, relative to Path.
	ConfigFile string `yaml:"config_file,omitempty"`
	// K8sManifests is the directory holding this repo's Kubernetes manifests.
	K8sManifests string `yaml:"k8s_manifests,omitempty"`
	// Namespace is the fallback when a Service manifest omits metadata.namespace.
	Namespace string `yaml:"namespace,omitempty"`
}

// Registry is the contents of workspace.yaml.
type Registry struct {
	Repos []RegistryEntry `yaml:"repos"`
}

// LoadWorkspace reads workspace.yaml, resolving manifest directories relative to it.
func LoadWorkspace(path string) (*Registry, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading registry %s: %w", path, err)
	}
	var reg Registry
	if err := yaml.Unmarshal(data, &reg); err != nil {
		return nil, fmt.Errorf("parsing registry %s: %w", path, err)
	}
	if len(reg.Repos) == 0 {
		return nil, fmt.Errorf("registry %s declares no repos", path)
	}

	base := filepath.Dir(path)
	for i := range reg.Repos {
		// Every path is resolved against the workspace file's own directory, so a
		// workspace can be checked out anywhere and used from any working
		// directory without absolute paths leaking into version control.
		for _, field := range []*string{
			&reg.Repos[i].Manifests,
			&reg.Repos[i].Path,
			&reg.Repos[i].K8sManifests,
		} {
			if *field != "" && !filepath.IsAbs(*field) {
				*field = filepath.Join(base, *field)
			}
		}
	}
	return &reg, nil
}

// LoadRepos reads every registered repo's three manifests from disk.
func LoadRepos(reg *Registry) ([]resolve.Repo, error) {
	out := make([]resolve.Repo, 0, len(reg.Repos))

	for _, entry := range reg.Repos {
		var routes manifest.RoutesManifest
		if err := readJSON(filepath.Join(entry.Manifests, "routes.json"), &routes); err != nil {
			return nil, err
		}
		var deps manifest.DependenciesManifest
		if err := readJSON(filepath.Join(entry.Manifests, "dependencies.json"), &deps); err != nil {
			return nil, err
		}
		cfg, err := readConfigMap(filepath.Join(entry.Manifests, "config-map.yaml"))
		if err != nil {
			return nil, err
		}

		out = append(out, resolve.Repo{
			Name:      entry.Name,
			Routes:    routes.Routes,
			DependsOn: deps.Dependencies,
			Config:    cfg,
		})
	}
	return out, nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("reading %s: %w", path, err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("parsing %s: %w", path, err)
	}
	return nil
}

// readConfigMap tolerates a missing file: a repo with no config-driven base URLs
// is legitimate, and should not block resolution for every other repo.
func readConfigMap(path string) (manifest.ConfigMap, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return manifest.ConfigMap{Values: map[string]string{}}, nil
	}
	if err != nil {
		return manifest.ConfigMap{}, fmt.Errorf("reading %s: %w", path, err)
	}
	var cfg manifest.ConfigMap
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return manifest.ConfigMap{}, fmt.Errorf("parsing %s: %w", path, err)
	}
	if cfg.Values == nil {
		cfg.Values = map[string]string{}
	}
	return cfg, nil
}
