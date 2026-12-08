# Sentinel: a self-healing, SLO-driven Kubernetes platform

**Goal:** Build a production-grade internal platform where a bad deploy is **detected by SLO burn rate, rolled back automatically, and explained in a postmortem**, with no human touching `kubectl`.

The project starts on a laptop at zero cost (kind) and finishes on Azure (AKS + Terraform). That way the expensive cloud phase only runs once the design already works.

---

## Why this is hard

| Hard problem | What you have to get right |
|---|---|
| Pull-based GitOps | CI never touches the cluster. CI writes to Git and Argo CD reconciles. Drift self-heals. |
| Progressive delivery | Canary releases gated on live Prometheus analysis. A failing canary aborts without a human. |
| Real SLOs | Multi-window, multi-burn-rate alerts (Google SRE workbook), not "CPU > 80%". |
| Full observability | Metrics + logs + traces correlated (exemplars → trace → logs) through OpenTelemetry. |
| Supply-chain security | Signed images (cosign keyless), SBOMs, admission policy that rejects unsigned images. |
| Chaos proven, not claimed | Scheduled pod kills, node drains and network latency. Each experiment has a hypothesis and a pass/fail. |
| IaC at cloud scale | Terraform modules for AKS, remote state, OIDC federation (no secrets in CI), policy checks on plans. |
| DR | Velero backup/restore, with a cluster rebuilt from Git + Terraform inside a measured RTO. |

---

## Architecture (end state)

```
 Dev push ──► GitHub Actions ──► test · build · Trivy · SBOM · cosign sign ──► GHCR
                    │
                    └─► commits new image tag to gitops/ (write-back)
                                     │
            ┌────────────────────────▼─────────────────────────┐
            │  Kubernetes (kind → AKS)                         │
            │  Argo CD ──► Argo Rollouts (canary 10→30→60→100) │
            │                 │  AnalysisTemplate queries      │
            │                 ▼                                │
            │  Prometheus ◄── orders-api (/metrics, OTel)      │
            │  Loki · Tempo · Grafana · Alertmanager           │
            │  Kyverno (verify signatures, PSS)  Calico (NP)   │
            │  Chaos Mesh · Velero · External Secrets          │
            └──────────────────────────────────────────────────┘
```

---

## Phases and acceptance criteria

Each phase is done only when its **acceptance test** passes and is written down in `docs/`.

### Phase 1: Foundation and GitOps ✅ *(scaffolded in this repo)*
- Go service `orders-api`: health/readiness probes, graceful drain, Prometheus metrics, **runtime fault injection**
- Distroless non-root image. Restricted Pod Security, default-deny NetworkPolicy, PDB, HPA, topology spread
- kind cluster with 4 nodes + Calico + Argo CD. CI builds, scans and writes back the tag
- **Acceptance:** run `kubectl delete deploy orders-api -n orders`. Argo CD restores it in < 60 s. A merge to `main` reaches the cluster with no manual step.

### Phase 2: Observability and SLOs ✅ *(built: see docs/slos.md)*
- kube-prometheus-stack installed **by Argo CD** (Helm chart + values from Git, app-of-apps)
- ServiceMonitor, SLO recording rules, multi-window burn-rate alerts and Grafana dashboard shipped **with the app**
- Rules generated from one source (`tools/gen_slo.py`) and **unit-tested with promtool in CI**
- In-cluster load generator, so every pod serves traffic and SLIs always have data
- **Acceptance:** `make break` (50 % errors on all pods) fires `OrdersAPIAvailabilityFastBurn` in ~10 min (the maths is in docs/slos.md). `make heal` resolves it within ~5 min. Logs and traces (Loki, Tempo, OpenTelemetry) move to Phase 2b.

### Phase 3: Progressive delivery and auto-rollback
- Replace the Deployment with an Argo Rollout. Canary steps are gated by an `AnalysisTemplate` using the SLO queries
- Ship a deliberately broken version (`FAULT_ERROR_RATE=0.15` baked in)
- **Acceptance:** the broken release aborts at the 10 % step and rolls back with **< 0.5 % of total requests failed**. Proven with k6 load running throughout.

### Phase 4: Supply chain and policy
- SBOM (Syft), keyless cosign signing in CI, Kyverno `verifyImages` + baseline policies
- Secrets via External Secrets Operator (Azure Key Vault in Phase 6)
- **Acceptance:** an unsigned image, or one with `:latest`, is **rejected at admission**. Trivy blocks a HIGH CVE in CI.

### Phase 5: Chaos engineering
- Chaos Mesh scheduled experiments: pod-kill, node drain, 200 ms network delay, DNS failure
- Write each as a hypothesis ("SLO holds while 1 of 3 nodes drains") with a pass/fail result
- **Acceptance:** 4 experiments documented. At least one real weakness found and fixed (they always find one).

### Phase 6: Azure, IaC and DR
- Terraform modules: VNet, AKS (Azure CNI Overlay, workload identity), ACR, Key Vault, remote state in Storage with locking
- GitHub → Azure OIDC federation (zero stored credentials). `terraform plan` on PRs with tflint + checkov
- Velero to Blob storage. Run a **game day**: destroy the cluster, rebuild from Terraform + Argo CD, restore data
- **Acceptance:** measured **RTO < 30 min** from `terraform destroy` to SLOs green. Cost guardrails: budget alert, nodes autoscale to 0 overnight.

### Phase 7: Capstone write-up
- Blameless postmortem of the chaos/game-day findings, an architecture decision record per major choice, and a demo video
- This becomes your portfolio piece and interview story ("walk me through a system you designed").

---

## Quick start

Prerequisites: Docker (8 GB+ for Docker), kind, kubectl, Go 1.24+, gcc (for `-race`).

```bash
make test        # Go unit tests (race detector)
make slo-test    # alert rules: promtool check + unit tests
make cluster     # kind + Calico + Argo CD, then Argo CD installs everything else from Git
make status      # Argo CD apps: monitoring, orders-api, loadgen

make grafana     # http://localhost:3000  (admin / sentinel-admin) -> "Sentinel / orders-api SLOs"
make break       # 50 % errors + 300 ms latency on every pod
make heal
make help        # everything else
```

Forking this? Replace `popesurprise` across the repo with your GitHub user (lowercase), and run `make pin-chart`.

## Repo layout

```
app/orders-api/        Go service + Dockerfile + tests
gitops/root.yaml       app-of-apps: the only manifest applied by hand
gitops/bootstrap/      Argo CD Applications (orders-api, monitoring, loadgen)
gitops/apps/           what those Applications sync (Kustomize)
gitops/platform/       platform config (Helm values for kube-prometheus-stack)
tools/gen_slo.py       single source for SLO rules, alerts and dashboard
tests/                 promtool rule files + alert unit tests
deploy/kind/           local cluster config
scripts/bootstrap.sh   one-shot local platform install
.github/workflows/     CI: test → build → scan → push → GitOps write-back; SLO rule tests
docs/                  ADRs, SLO definitions, chaos reports, postmortems
```
