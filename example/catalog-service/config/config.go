// Package config holds catalog-service's runtime configuration.
package config

import "net/http"

// AppConfig is loaded from config/production.toml at startup.
type AppConfig struct {
	// OrdersServiceURL is the base URL for order acknowledgement calls.
	OrdersServiceURL string
	Port             string
}

// Config is the process-wide configuration.
var Config AppConfig

// HTTPClient is the shared outbound client.
var HTTPClient = &http.Client{}
