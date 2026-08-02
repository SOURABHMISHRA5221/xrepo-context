// Package config holds orders-service's runtime configuration.
package config

import "net/http"

// AppConfig is loaded from config/production.toml at startup.
type AppConfig struct {
	// CatalogServiceURL is the base URL for featured-catalog lookups.
	CatalogServiceURL string
	// PricingServiceURL points at a service outside this workspace, so calls
	// using it resolve to no registered repository.
	PricingServiceURL string
	Port              string
}

// Config is the process-wide configuration.
var Config AppConfig

// HTTPClient is the shared outbound client.
var HTTPClient = &http.Client{}
