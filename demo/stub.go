//go:build ignore

// Stub catalog-service for the demo.
//
// Serves the catalog route returning either a correct or a deliberately wrong
// item_count, so the replay tool has a real endpoint to re-issue against.
//
//	go run demo/stub.go -items 7   downstream healthy
//	go run demo/stub.go -items 0   fault deliberately introduced downstream
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:18080", "listen address")
	items := flag.Int("items", 7, "item_count value to return")
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s", r.Method, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"item_count":  *items,
			"total_items": 12,
			"tenant":      "en",
		})
	})

	log.Printf("stub catalog-service on %s returning item_count=%d", *addr, *items)
	log.Fatal(http.ListenAndServe(*addr, mux))
}
