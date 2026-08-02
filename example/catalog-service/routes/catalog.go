// Package routes holds catalog-service's HTTP handlers.
package routes

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"catalog-service/model"
)

// CatalogDetails serves the catalog payload for one tenant and catalog id.
//
// It is the sample repository's stand-in for a real-world handler that is mostly
// a read, but not entirely side-effect free:
//
//   - the SyncSeenItems call below runs only for a specific request body, and
//   - the cache refresh at the end runs on every request, including GET.
//
// That combination is why replay authorization in this project is scoped to a
// payload rather than to a route.
func CatalogDetails(c echo.Context) error {
	tenant := c.Param("tenant")
	catalogID := c.Param("catalog_id")

	if tenant == "" || catalogID == "" {
		return echo.NewHTTPError(http.StatusBadRequest)
	}

	var req model.CatalogRequest
	if c.Request().Method == echo.POST {
		if err := c.Bind(&req); err != nil {
			return echo.NewHTTPError(http.StatusUnprocessableEntity)
		}
	}

	// Write path: reached only when the caller sends a non-empty seen list.
	if req.IncludeArchived && len(req.SeenIDs) > 0 {
		go model.SyncSeenItems(req.SeenIDs, tenant)
	}

	data, err := model.FetchCatalog(tenant, catalogID, req)
	if err != nil {
		return echo.NewHTTPError(http.StatusInternalServerError)
	}

	// Unconditional background write: an idempotent cache refresh derived from
	// the same read. It happens on every request, GET included.
	model.RefreshCatalogCache(tenant, catalogID, data)

	return c.JSON(http.StatusOK, data)
}

// UpsertItem writes item state. Nothing in this repository ever authorizes
// replaying it; it exists so the manifests contain a route that must stay refused.
func UpsertItem(c echo.Context) error {
	return c.NoContent(http.StatusNoContent)
}

// InventorySummary is a plain read with no cross-service caller.
func InventorySummary(c echo.Context) error {
	return c.JSON(http.StatusOK, model.InventorySummary())
}

// InventoryBySKU is a plain read with no cross-service caller.
func InventoryBySKU(c echo.Context) error {
	return c.JSON(http.StatusOK, model.InventoryFor(c.Param("sku")))
}
