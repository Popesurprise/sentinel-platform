#!/usr/bin/env bash
# Set fault injection on EVERY orders-api pod (port-forward to a Service only reaches one).
# Usage: scripts/faults.sh <error_rate 0..1> <latency_ms>
set -euo pipefail
ERR=${1:?error rate 0..1}; LAT=${2:?latency ms}
PORT=18080
pods=$(kubectl -n orders get pods -l app.kubernetes.io/name=orders-api \
  --field-selector=status.phase=Running -o name)
[ -n "$pods" ] || { echo "no running orders-api pods" >&2; exit 1; }
for pod in $pods; do
  kubectl -n orders port-forward "$pod" "$PORT:8080" >/dev/null 2>&1 &
  pf=$!
  for _ in $(seq 30); do curl -sf "localhost:$PORT/healthz" >/dev/null && break; sleep 0.2; done
  printf '%-40s %s\n' "$pod" \
    "$(curl -s -X PUT "localhost:$PORT/admin/faults" -d "{\"error_rate\":$ERR,\"latency_ms\":$LAT}")"
  kill "$pf" 2>/dev/null; wait "$pf" 2>/dev/null || true
done
echo "Note: pods created after this (restarts, HPA scale-out) start healthy."
