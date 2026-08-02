package model

import (
	"bytes"
	"encoding/json"
	"net/http"

	"catalog-service/config"
)

// SyncSeenItems reports seen item ids back to orders-service.
//
// This is the return leg of a genuine cycle: orders-service calls catalog-service,
// and catalog-service calls orders-service. The traversal in this project has to
// terminate on that structure rather than on a timeout.
//
// Its body is assembled from a runtime value, so no payload-scoped replay tag can
// ever cover it — which is the correct outcome for a call that writes.
func SyncSeenItems(seenIDs []string, tenant string) {
	if len(seenIDs) == 0 {
		return
	}

	payload := SeenAck{SeenIDs: seenIDs, Tenant: tenant}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}

	url := config.Config.OrdersServiceURL + "en/v2/orders/ack"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewBuffer(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := config.HTTPClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
}

// SeenAck is the body sent to orders-service.
type SeenAck struct {
	SeenIDs []string `json:"seen_ids"`
	Tenant  string   `json:"tenant"`
}
