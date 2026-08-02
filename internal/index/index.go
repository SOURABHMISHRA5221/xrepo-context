package index

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/SOURABHMISHRA5221/xrepo-context/internal/manifest"
	"github.com/SOURABHMISHRA5221/xrepo-context/internal/resolve"
)

// manifestFiles are the per-repo inputs whose contents define the index.
var manifestFiles = []string{"routes.json", "dependencies.json", "config-map.yaml"}

// Index is the combined, static view over every registered repo.
//
// It is a lookup table over facts extracted at merge/reindex time. Nothing here is
// derived from live traffic, and it is not intended to be consulted per request.
type Index struct {
	mu       sync.RWMutex
	registry *Registry
	repos    []resolve.Repo
	edges    []manifest.ResolvedEdge
	// fingerprint is the hash of all manifest contents, used to skip rebuilds.
	fingerprint string
}

// Owner is the answer to "which repo serves this route".
type Owner struct {
	Repo    string `json:"repo"`
	Route   string `json:"route"`
	Method  string `json:"method"`
	Handler string `json:"handler"`
	File    string `json:"file"`
	Line    int    `json:"line"`
}

// New builds an index from a registry path.
func New(registryPath string) (*Index, error) {
	reg, err := LoadWorkspace(registryPath)
	if err != nil {
		return nil, err
	}
	idx := &Index{registry: reg}
	if err := idx.rebuild(); err != nil {
		return nil, err
	}
	return idx, nil
}

// Refresh rebuilds the index only when a manifest's contents have changed.
// It reports whether a rebuild actually happened.
func (i *Index) Refresh() (bool, error) {
	fp, err := i.computeFingerprint()
	if err != nil {
		return false, err
	}

	i.mu.RLock()
	unchanged := fp == i.fingerprint
	i.mu.RUnlock()
	if unchanged {
		return false, nil
	}
	if err := i.rebuild(); err != nil {
		return false, err
	}
	return true, nil
}

func (i *Index) rebuild() error {
	repos, err := LoadRepos(i.registry)
	if err != nil {
		return err
	}
	fp, err := i.computeFingerprint()
	if err != nil {
		return err
	}
	edges := resolve.Resolve(repos)

	i.mu.Lock()
	defer i.mu.Unlock()
	i.repos, i.edges, i.fingerprint = repos, edges, fp
	return nil
}

// computeFingerprint hashes manifest contents rather than mtimes, so a rewrite
// that produces identical output does not force a rebuild.
func (i *Index) computeFingerprint() (string, error) {
	h := sha256.New()
	for _, entry := range i.registry.Repos {
		for _, name := range manifestFiles {
			path := filepath.Join(entry.Manifests, name)
			data, err := os.ReadFile(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return "", fmt.Errorf("fingerprinting %s: %w", path, err)
			}
			fmt.Fprintf(h, "%s\x00%d\x00", path, len(data))
			h.Write(data)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// OwnerOfRoute answers lookup (a): which registered repo serves a route.
//
// The argument may be a registered pattern, a concrete path, or a full URL; all
// three are resolved through the same parameter-aware matcher, so a caller need
// not know the target's parameter names to find the owner.
func (i *Index) OwnerOfRoute(route, method string) []Owner {
	i.mu.RLock()
	defer i.mu.RUnlock()

	var out []Owner
	best := -1

	for _, repo := range i.repos {
		path := route
		if stripped, ok := stripAnyBase(route, repo.Config.AllBaseURLs()); ok {
			path = stripped
		}
		for _, r := range repo.Routes {
			if method != "" && !resolve.MethodsMatch(method, r.Method) {
				continue
			}
			if r.Pattern != route {
				if _, ok := resolve.MatchPath(r.Pattern, path); !ok {
					continue
				}
			}
			score := resolve.Specificity(r.Pattern)
			owner := Owner{
				Repo: repo.Name, Route: r.Pattern, Method: r.Method,
				Handler: r.HandlerSymbol, File: r.File, Line: r.Line,
			}
			switch {
			case score > best:
				best, out = score, []Owner{owner}
			case score == best:
				out = append(out, owner)
			}
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if out[a].Repo != out[b].Repo {
			return out[a].Repo < out[b].Repo
		}
		return out[a].Method < out[b].Method
	})
	return out
}

// DependenciesOf answers lookup (b): a repo's outbound calls on other registered repos.
func (i *Index) DependenciesOf(repo string) []manifest.ResolvedEdge {
	i.mu.RLock()
	defer i.mu.RUnlock()

	out := []manifest.ResolvedEdge{}
	for _, e := range i.edges {
		if e.SourceRepo == repo {
			out = append(out, e)
		}
	}
	return out
}

// Edges returns every resolved cross-repo edge.
func (i *Index) Edges() []manifest.ResolvedEdge {
	i.mu.RLock()
	defer i.mu.RUnlock()
	out := make([]manifest.ResolvedEdge, len(i.edges))
	copy(out, i.edges)
	return out
}

// Repos returns the loaded repositories.
func (i *Index) Repos() []resolve.Repo {
	i.mu.RLock()
	defer i.mu.RUnlock()
	out := make([]resolve.Repo, len(i.repos))
	copy(out, i.repos)
	return out
}

// Repo looks up a single registered repository by name.
func (i *Index) Repo(name string) (resolve.Repo, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	for _, r := range i.repos {
		if r.Name == name {
			return r, true
		}
	}
	return resolve.Repo{}, false
}

// WorkspaceEntryFor returns the on-disk locations registered for a repo.
func (i *Index) WorkspaceEntryFor(name string) (RegistryEntry, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	for _, e := range i.registry.Repos {
		if e.Name == name {
			return e, true
		}
	}
	return RegistryEntry{}, false
}

func stripAnyBase(route string, bases []string) (string, bool) {
	return resolve.StripBase(route, bases)
}
