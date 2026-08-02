// Package routes holds orders-service's HTTP handlers.
package routes

import (
	"net/http"

	"github.com/labstack/echo/v4"

	"orders-service/model"
)

// ListOrders is the v1 order listing.
func ListOrders(c echo.Context) error {
	summary := model.BuildOrderSummary(c.Request().Context(), c.Param("tenant"))
	return c.JSON(http.StatusOK, summary)
}

// ListOrdersV2 is the v2 order listing. It reaches the same catalog call, so both
// handlers appear as entry points for that dependency.
func ListOrdersV2(c echo.Context) error {
	summary := model.BuildOrderSummary(c.Request().Context(), c.Param("tenant"))
	return c.JSON(http.StatusOK, summary)
}

// AckOrders receives seen-item acknowledgements from catalog-service. This is the
// route that closes the cycle between the two services.
func AckOrders(c echo.Context) error {
	return c.NoContent(http.StatusAccepted)
}

// OrderDetail is a plain read with no cross-service caller.
func OrderDetail(c echo.Context) error {
	return c.JSON(http.StatusOK, map[string]string{"order_id": c.Param("order_id")})
}
