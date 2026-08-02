// Package configsync derives a repo's config map from sources that already exist
// — the service's own TOML config and its Kubernetes Service manifests — so the
// values cannot silently drift from what actually runs.
//
// A hand-maintained config map fails quietly: a stale base URL stops resolving
// edges without erroring, and the layer reports "no cross-repo dependency" when
// the dependency is simply unrecognised.
package configsync

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// serviceURLSuffix marks the config keys that name another service.
//
// Matched case-insensitively: Go codebases spell the initialism both ways
// ("CatalogServiceURL" and "CatalogServiceUrl"), and a case-sensitive check
// silently finds nothing in half of them.
const serviceURLSuffix = "url"

// TopLevelStrings reads the string values declared before a TOML file's first
// [section] header.
//
// Only top-level keys are read. The service URLs in both pilot repos are declared
// there, and section-scoped keys can repeat names that would otherwise collide.
func TopLevelStrings(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	defer file.Close()

	out := map[string]string{}
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// Everything from the first table header onward is section-scoped.
		if strings.HasPrefix(line, "[") {
			break
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		unquoted, err := strconv.Unquote(value)
		if err != nil {
			continue // not a string scalar: arrays, numbers, booleans
		}
		out[key] = unquoted
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("scanning %s: %w", path, err)
	}
	return out, nil
}

// ServiceURLValues selects the entries that name another HTTP service and keys
// them the way they are written in Go source, so they match the raw expressions
// the extractor records.
func ServiceURLValues(tomlValues map[string]string, selectorPrefix string) map[string]string {
	out := map[string]string{}
	for key, value := range tomlValues {
		if !strings.HasSuffix(strings.ToLower(key), serviceURLSuffix) {
			continue
		}
		if !strings.Contains(value, "://") {
			continue
		}
		out[selectorPrefix+key] = value
	}
	return out
}
