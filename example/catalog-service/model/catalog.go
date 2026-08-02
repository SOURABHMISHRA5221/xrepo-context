package model

// CatalogRequest is the body CatalogDetails accepts on POST.
type CatalogRequest struct {
	IncludeArchived bool     `json:"include_archived"`
	SeenIDs         []string `json:"seen_ids"`
}

// Catalog is the response payload.
type Catalog struct {
	Tenant     string   `json:"tenant"`
	CatalogID  string   `json:"catalog_id"`
	ItemCount  int      `json:"item_count"`
	TotalItems int      `json:"total_items"`
	Items      []string `json:"items"`
}

// FetchCatalog loads a catalog. The sample implementation returns static data.
func FetchCatalog(tenant, catalogID string, req CatalogRequest) (*Catalog, error) {
	return &Catalog{
		Tenant:     tenant,
		CatalogID:  catalogID,
		ItemCount:  7,
		TotalItems: 12,
		Items:      []string{"item-1", "item-2"},
	}, nil
}

// RefreshCatalogCache rewrites the cached catalog for this tenant.
//
// It is an idempotent write derived from the same read, which is why a replay of
// CatalogDetails converges to the state a real call would have left.
func RefreshCatalogCache(tenant, catalogID string, data *Catalog) {}

// InventorySummary returns aggregate inventory. No cross-service caller.
func InventorySummary() map[string]int { return map[string]int{"skus": 128} }

// InventoryFor returns inventory for one SKU. No cross-service caller.
func InventoryFor(sku string) map[string]any { return map[string]any{"sku": sku, "on_hand": 4} }
