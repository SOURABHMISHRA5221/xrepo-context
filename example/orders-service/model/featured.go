package model

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"orders-service/config"
)

// catalogFeaturedPath is appended to CatalogServiceURL from config.
//
// Nothing in the source ever spells out the full URL, which is the entire
// difficulty: a scanner looking for string literals that look like endpoints
// finds this constant and learns nothing about which service serves it.
const catalogFeaturedPath = "en/v1/catalog/featured"

// catalogFeaturedURL assembles the catalog endpoint from configuration.
//
// The empty-config fallback and the trailing-slash fixup are both conditional
// reassignments. A resolver that took the last write would report the fallback
// host; the first top-level assignment is the one that describes the real call.
func catalogFeaturedURL() string {
	base := strings.TrimSpace(config.Config.CatalogServiceURL)
	if base == "" {
		base = "https://catalog.example.com/"
	}
	if !strings.HasSuffix(base, "/") {
		base += "/"
	}
	return base + catalogFeaturedPath
}

// FeaturedCatalog is the subset of the catalog response this service consumes.
type FeaturedCatalog struct {
	ItemCount  int      `json:"item_count"`
	TotalItems int      `json:"total_items"`
	Items      []string `json:"items"`
}

// fetchFeaturedFromCatalogAPI retrieves the featured catalog for the caller.
//
// The request body is a fixed literal. Because it never varies, the payload the
// tooling authorizes for replay is the payload production actually sends — and
// because IncludeArchived is false with an empty seen list, the write path inside
// catalog-service's handler is unreachable for this caller.
func fetchFeaturedFromCatalogAPI(ctx context.Context, tenant string) (*FeaturedCatalog, error) {
	url := catalogFeaturedURL()

	payload := map[string]interface{}{
		"include_archived": false,
		"seen_ids":         []string{},
	}
	jsonData, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-tenant", tenant)

	resp, err := config.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("catalog API returned status %d", resp.StatusCode)
	}

	var catalog FeaturedCatalog
	if err := json.NewDecoder(resp.Body).Decode(&catalog); err != nil {
		return nil, err
	}
	return &catalog, nil
}

// BuildOrderSummary assembles the order summary shown to a user.
//
// This is the function whose output a user reports as wrong; the value it
// displays originates two services away.
func BuildOrderSummary(ctx context.Context, tenant string) OrderSummary {
	catalog, err := fetchFeaturedFromCatalogAPI(ctx, tenant)

	summary := OrderSummary{Tenant: tenant}
	if err != nil || catalog == nil {
		return summary
	}

	summary.ItemCount = catalog.ItemCount
	summary.TotalItems = catalog.TotalItems
	return summary
}

// OrderSummary is what the handlers return.
type OrderSummary struct {
	Tenant     string `json:"tenant"`
	ItemCount  int    `json:"item_count"`
	TotalItems int    `json:"total_items"`
}
