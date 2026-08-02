#!/usr/bin/env bash
# End-to-end demo. Run from anywhere; it locates the repository itself.
#
# Starts a stub catalog-service, points the demo workspace at it, and exercises
# the diagnose path in both fault directions plus the safety rails.
set -euo pipefail

cd "$(dirname "$0")/.."

BIN=$(mktemp -d)/stub
go build -o "$BIN" demo/stub.go

stub_pid=""
cleanup() { [[ -n "$stub_pid" ]] && kill "$stub_pid" 2>/dev/null || true; }
trap cleanup EXIT

start_stub() {
  cleanup
  "$BIN" -items "$1" >/dev/null 2>&1 &
  stub_pid=$!
  for _ in {1..40}; do
    curl -sf -o /dev/null "http://127.0.0.1:18080/en/v1/catalog/featured" && return
    sleep 0.1
  done
  echo "stub failed to start" >&2
  exit 1
}

diagnose() {
  go run ./cmd/xrepo diagnose orders-service --workspace demo/workspace.yaml \
    --from-function fetchFeaturedFromCatalogAPI \
    --query "why is the item count on the order summary wrong" \
    --expected 7 --actual 0 --compare-field item_count \
    --header x-tenant=en "$@"
}

cat <<'NOTE'
NOTE ON WHAT THIS DEMO PROVES

The downstream here is a stub whose response is fixed by a CLI flag, so no single
run below is evidence about a real service. Read across the runs, not within one:
the same caller, the same payload, and the same tooling produce different verdicts
purely because the downstream's answer changed. That discrimination is the claim.

The ownership mapping is the part that reflects real analysis — it comes from
manifests extracted from the Go sources under example/, not from the stub.

NOTE

echo "=============================================================="
echo "1. WHO OWNS IT + fault deliberately in catalog-service"
echo "   stub returns item_count=0, the wrong value already seen"
echo "=============================================================="
start_stub 0
diagnose
echo

echo "=============================================================="
echo "2. Fault deliberately in orders-service's parsing"
echo "   stub returns the correct item_count=7, failure reproduces"
echo "=============================================================="
start_stub 7
diagnose --reproducible
echo

echo "=============================================================="
echo "3. Same healthy downstream, reproducibility unknown"
echo "   must hedge instead of blaming the caller"
echo "=============================================================="
diagnose
echo

echo "=============================================================="
echo "4. Circular dependency does not run away"
echo "   catalog-service calls back into orders-service"
echo "=============================================================="
go run ./cmd/xrepo trace orders-service --workspace demo/workspace.yaml --query "cycle check from orders-service"
echo
go run ./cmd/xrepo trace catalog-service --workspace demo/workspace.yaml --query "cycle check from catalog-service"
echo

echo "=============================================================="
echo "5. Replay refuses a route with no safe-to-replay tag"
echo "   SyncSeenItems -> orders-service /:tenant/v2/orders/ack"
echo "=============================================================="
go run ./cmd/xrepo diagnose catalog-service --workspace demo/workspace.yaml \
  --from-function SyncSeenItems \
  --query "is the seen-item sync wrong" \
  --expected ok --actual missing --compare-field status
