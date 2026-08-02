// Command catalog-service is a sample provider service.
//
// It exists so the extractor and resolver in this repository have real Go source
// to run against, rather than hand-written fixtures. The route below is
// deliberately parameterized: /:tenant/v1/catalog/:catalog_id never string-equals
// the concrete path a caller builds, which is the case a naive matcher misses.
package main

import (
	"github.com/labstack/echo/v4"

	"catalog-service/routes"
)

func main() {
	e := echo.New()
	initHealth(e)
	initCatalog(e)
	initInventory(e)
	e.Logger.Fatal(e.Start(":8080"))
}

func initHealth(e *echo.Echo) {
	e.GET("/health", func(c echo.Context) error {
		return c.String(200, "ok")
	})
}

func initCatalog(e *echo.Echo) {
	// Both verbs share one handler. Only POST is called across services.
	e.GET("/:tenant/v1/catalog/:catalog_id", routes.CatalogDetails)
	e.POST("/:tenant/v1/catalog/:catalog_id", routes.CatalogDetails)
	e.POST("/:tenant/v1/catalog/:catalog_id/item/:item_id", routes.UpsertItem)
}

func initInventory(e *echo.Echo) {
	e.GET("/v1/inventory/summary", routes.InventorySummary)
	e.GET("/v1/inventory/:sku", routes.InventoryBySKU)
}
