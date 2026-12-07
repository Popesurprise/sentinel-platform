#!/usr/bin/env bash
# Phase 1 bootstrap: kind cluster + Calico + metrics-server + Argo CD, then hand over to GitOps.
# Idempotent: safe to re-run.
set -euo pipefail

CLUSTER=sentinel
CALICO_VERSION=${CALICO_VERSION:-v3.28.2}
ARGOCD_VERSION=${ARGOCD_VERSION:-v2.13.3}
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

echo ">> Register orders-api with Argo CD"
kubectl apply -f "$ROOT/gitops/bootstrap/orders-api-app.yaml"

PASS=$(kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d)
cat <<EOF

Done. Argo CD UI:
  kubectl -n argocd port-forward svc/argocd-server 8443:443
  https://localhost:8443  (admin / $PASS)
EOF
