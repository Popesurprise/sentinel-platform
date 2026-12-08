#!/usr/bin/env bash
# Phase 1 bootstrap: kind cluster + Calico + metrics-server + Argo CD, then hand over to GitOps.
# Idempotent: safe to re-run.
set -euo pipefail

CLUSTER=sentinel
CALICO_VERSION=${CALICO_VERSION:-v3.28.2}
ARGOCD_VERSION=${ARGOCD_VERSION:-v3.6.4}
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

need() { command -v "$1" >/dev/null || { echo "missing: $1" >&2; exit 1; }; }
for t in docker kind kubectl; do need "$t"; done

if ! kind get clusters | grep -qx "$CLUSTER"; then
  kind create cluster --config "$ROOT/deploy/kind/cluster.yaml"
fi
kubectl config use-context "kind-$CLUSTER"

echo ">> Calico (NetworkPolicy enforcement)"
kubectl apply --server-side -f "https://raw.githubusercontent.com/projectcalico/calico/${CALICO_VERSION}/manifests/calico.yaml"
kubectl -n kube-system rollout status ds/calico-node --timeout=300s

echo ">> metrics-server (for HPA)"
kubectl apply -f https://github.com/kubernetes-sigs/metrics-server/releases/latest/download/components.yaml
kubectl -n kube-system patch deploy metrics-server --type=json \
  -p='[{"op":"add","path":"/spec/template/spec/containers/0/args/-","value":"--kubelet-insecure-tls"}]' || true

echo ">> Argo CD"
kubectl create namespace argocd --dry-run=client -o yaml | kubectl apply -f -
kubectl apply -n argocd --server-side -f "https://raw.githubusercontent.com/argoproj/argo-cd/${ARGOCD_VERSION}/manifests/install.yaml"
kubectl -n argocd rollout status deploy/argocd-server --timeout=300s

echo ">> Hand over to GitOps: root app-of-apps (creates every Application in gitops/bootstrap/)"
kubectl apply -f "$ROOT/gitops/root.yaml"

PASS=$(kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d)
cat <<EOF

Done. Argo CD now installs monitoring, orders-api and loadgen from Git (allow ~5 min).
  make status    # watch the apps go Synced/Healthy
  make argocd    # https://localhost:8443  (admin / $PASS)
  make grafana   # http://localhost:3000   (admin / sentinel-admin)
EOF
