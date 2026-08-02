package configsync

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// clusterDomain is the in-cluster DNS suffix these services resolve under.
const clusterDomain = "svc.cluster.local"

// k8sService is the subset of a Kubernetes Service manifest that determines the
// address other services reach it at.
type k8sService struct {
	Kind     string `yaml:"kind"`
	Metadata struct {
		Name      string `yaml:"name"`
		Namespace string `yaml:"namespace"`
	} `yaml:"metadata"`
	Spec struct {
		Ports []struct {
			Name string `yaml:"name"`
			Port int    `yaml:"port"`
		} `yaml:"ports"`
	} `yaml:"spec"`
}

// BaseURLsFromK8s derives every in-cluster base URL a service answers on, by
// reading the Service manifests under dir.
//
// Only REST ports are returned. A gRPC port on the same Service is a different
// protocol and would never match an HTTP route.
func BaseURLsFromK8s(dir, namespaceFallback string) ([]string, error) {
	var out []string

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !isYAML(path) {
			return nil
		}
		services, readErr := decodeServices(path)
		if readErr != nil {
			return readErr
		}
		for _, svc := range services {
			namespace := svc.Metadata.Namespace
			if namespace == "" {
				namespace = namespaceFallback
			}
			if svc.Metadata.Name == "" || namespace == "" {
				continue
			}
			for _, port := range svc.Spec.Ports {
				if isGRPCPort(port.Name) {
					continue
				}
				out = append(out, fmt.Sprintf("http://%s.%s.%s:%d/",
					svc.Metadata.Name, namespace, clusterDomain, port.Port))
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("scanning %s: %w", dir, err)
	}

	sort.Strings(out)
	return dedupe(out), nil
}

func decodeServices(path string) ([]k8sService, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	defer file.Close()

	var out []k8sService
	decoder := yaml.NewDecoder(file)
	for {
		var doc k8sService
		err := decoder.Decode(&doc)
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			// A manifest this tool cannot parse (templating, unusual anchors) is
			// skipped rather than fatal: one odd file must not block deriving
			// every other service's address.
			return out, nil
		}
		if doc.Kind == "Service" {
			out = append(out, doc)
		}
	}
}

func isYAML(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".yml" || ext == ".yaml"
}

// isGRPCPort recognises the naming convention these manifests use ("read-grpc").
func isGRPCPort(name string) bool {
	return strings.Contains(strings.ToLower(name), "grpc")
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
