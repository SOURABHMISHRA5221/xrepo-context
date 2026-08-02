// Command orders-service is a sample consumer service.
//
// It calls catalog-service through a URL assembled from configuration, which is
// the case this project exists to resolve.
package main

import (
	"github.com/labstack/echo/v4"

	"orders-service/routes"
)

func main() {
	e := echo.New()
	initHealth(e)
	initOrders(e)
	initAck(e)
	e.Logger.Fatal(e.Start(":8080"))
}

func initHealth(e *echo.Echo) {
	e.GET("/health", func(c echo.Context) error {
		return c.String(200, "ok")
	})
}

func initOrders(e *echo.Echo) {
	// A route group, to exercise prefix resolution during extraction.
	group := e.Group("/:tenant/v1/orders")
	group.GET("/list", routes.ListOrders)
	group.GET("/detail/:order_id", routes.OrderDetail)

	e.GET("/:tenant/v2/orders/list", routes.ListOrdersV2)
}

func initAck(e *echo.Echo) {
	e.POST("/:tenant/v2/orders/ack", routes.AckOrders)
}
