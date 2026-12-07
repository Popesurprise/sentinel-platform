# Sentinel: Building a Self-Healing, SLO-Driven Kubernetes Platform

## Project Goal

Build a production-grade, self-healing Kubernetes platform that can detect application failures through Service Level Objective (SLO) violations, automatically roll back problematic deployments, and generate a postmortem explaining what happened and why.

The entire process should happen without requiring a human to intervene or manually run `kubectl` commands.

We'll start locally using **kind (Kubernetes in Docker)** at zero infrastructure cost, then move the completed platform to **Azure Kubernetes Service (AKS)** using Terraform.

The idea is simple: prove that the architecture works locally before introducing cloud infrastructure and its associated costs.

---

## 1. What Makes This Project Challenging?

Sentinel brings together several advanced platform engineering concepts. The challenge isn't simply installing tools or getting individual components running. It's making them work together as one reliable, automated system.

| Engineering Challenge | What We Need to Achieve |
|---|---|
| **Pull-Based GitOps** | CI should never deploy directly to Kubernetes. GitHub Actions updates the GitOps repository, and Argo CD handles reconciliation. Any manual drift should be detected and corrected automatically. |
| **Progressive Delivery** | New releases should go through controlled canary deployments. Argo Rollouts uses live Prometheus analysis to determine whether a release should continue or be automatically rolled back. |
| **Real SLO Monitoring** | Implement multi-window, multi-burn-rate alerting based on Google's SRE Workbook rather than relying on basic infrastructure thresholds such as CPU usage. |
| **End-to-End Observability** | Collect and correlate metrics, logs, and distributed traces using OpenTelemetry. A latency spike should be traceable from a Grafana dashboard to the exact request and its associated logs. |
| **Software Supply Chain Security** | Generate SBOMs, scan container images, sign images using Cosign keyless signing, and enforce admission policies that reject unsigned or untrusted images. |
| **Chaos Engineering** | Introduce controlled failures, including pod termination, node drains, and network latency. Every experiment must have a documented hypothesis and measurable pass/fail criteria. |
| **Cloud Infrastructure and IaC** | Build reusable Terraform modules for AKS, configure remote state, implement GitHub-to-Azure OIDC federation, and enforce infrastructure security checks before applying changes. |
| **Disaster Recovery** | Use Velero for Kubernetes backups and restoration. Demonstrate that the entire cluster can be rebuilt from Terraform and Git, with a measured recovery time. |

---

## 2. Target Architecture

The final architecture will look like this:

```text
 Developer Push
       |
       v
 GitHub Actions
       |
       +----> Unit Tests
       +----> Build Container Image
       +----> Trivy Security Scan
       +----> Generate SBOM
       +----> Cosign Image Signing
       |
       v
      GHCR
       |
       +----> Update Image Tag in GitOps Repository
                         |
                         v
             +---------------------------+
             |     Kubernetes Cluster    |
             |      (kind → AKS)         |
             |                           |
             |       Argo CD             |
             |          |                |
             |          v                |
             |     Argo Rollouts         |
             |          |                |
             |    Canary Deployment      |
             |     10% → 30% → 60% → 100%|
             |          |                |
             |          v                |
             |   AnalysisTemplate        |
             |   (Prometheus SLO Queries)|
             |          |                |
             |          v                |
             |      orders-api           |
             |                           |
             |---------------------------|
             |       Observability       |
             |                           |
             |  Prometheus               |
             |  Loki                     |
             |  Tempo                    |
             |  Grafana                  |
             |  Alertmanager             |
             |  OpenTelemetry Collector  |
             |                           |
             |---------------------------|
             |       Security            |
             |                           |
             |  Kyverno                  |
             |  Cosign Verification      |
             |  Pod Security Standards   |
             |  Calico Network Policies  |
             |                           |
             |---------------------------|
             |    Resilience & DR        |
             |                           |
             |  Chaos Mesh               |
             |  Velero                   |
             |  External Secrets         |
             +---------------------------+
```

The architecture should work the same way locally and in Azure, with environment-specific configurations rather than completely different deployment designs.

---

## 3. Implementation Roadmap

The project is divided into seven phases. Each phase must be completed and validated before moving to the next.

Every phase must have its implementation notes, test results, and acceptance evidence documented in the `docs/` directory.

### Phase 1: Foundation and GitOps

<badge color="success">Scaffolded in the repository</badge>

**Objective:** Establish the application, Kubernetes environment, and automated GitOps deployment workflow.

We'll build a Go-based application called `orders-api` with the following capabilities:

- Health and readiness probes.
- Graceful shutdown and connection draining.
- Prometheus metrics.
- Runtime fault injection for testing application failures.
- Unit tests with Go's race detector.

The application will run in a minimal, distroless, non-root container.

The Kubernetes deployment will include:

- Restricted Pod Security Standards.
- Default-deny NetworkPolicies.
- Pod Disruption Budgets.
- Horizontal Pod Autoscaling.
- Topology spread constraints.

**Infrastructure and automation:**

- Create a four-node kind cluster.
- Install Calico for network policies.
- Deploy Argo CD.
- Configure GitHub Actions to test, build, scan, and publish container images.
- Configure the CI pipeline to update the image tag in the GitOps repository.
- Let Argo CD handle deployment and reconciliation.

**Acceptance Criteria**

We consider this phase complete when:

1. Manually deleting the application deployment using `kubectl delete deploy orders-api -n orders` results in Argo CD automatically restoring it in less than 60 seconds.
2. Merging a change into `main` results in the updated application reaching the cluster without anyone manually deploying it.
3. All application tests pass.

### Phase 2: Observability and SLOs

**Objective:** Build an observability stack that provides visibility into application health, performance, and reliability.

We'll deploy:

- kube-prometheus-stack for metrics collection and monitoring.
- Loki for centralized log aggregation.
- Tempo for distributed tracing.
- Grafana for dashboards and visualization.
- OpenTelemetry Collector for receiving and processing telemetry data.

The `orders-api` application will also be instrumented to generate distributed traces.

**Define meaningful SLOs**

We'll establish two primary service-level objectives:

- **Availability:** 99.5% over a rolling 30-day window.
- **Latency:** 95% of requests should complete in less than 250 ms over a rolling 30-day window.

We'll implement multi-window, multi-burn-rate alerting based on Google's SRE Workbook.

Initial alert configurations:

- 1-hour / 5-minute windows at 14.4x burn rate.
- 6-hour / 30-minute windows at 6x burn rate.

Grafana will provide an SLO dashboard showing availability, latency, error-budget consumption, and remaining error budget.

**Acceptance Criteria**

1. Running `make break` introduces application failures that trigger the appropriate alert within five minutes.
2. Running `make heal` restores normal application behaviour.
3. From a Grafana latency spike, we can navigate to the corresponding distributed trace and identify the associated application logs.
4. The SLO dashboard accurately reflects the application's reliability and error budget.

### Phase 3: Progressive Delivery and Automatic Rollback

**Objective:** Make application releases safer by introducing automated canary deployments and rollback mechanisms.

We'll replace the standard Kubernetes Deployment with an Argo Rollout.

The release strategy will gradually expose new versions to traffic:

```text
10% → 30% → 60% → 100%
```

At each stage, Argo Rollouts will evaluate an AnalysisTemplate that queries Prometheus using our defined SLO metrics.

If the new version starts violating the defined thresholds, the rollout should automatically abort and return traffic to the previous stable version.

**Failure Simulation**

We'll deliberately introduce a broken application version with:

```bash
FAULT_ERROR_RATE=0.15
```

This version will generate a 15% error rate, allowing us to test whether the platform can identify a bad release and roll it back without human intervention.

**Acceptance Criteria**

1. The deliberately broken release is detected at the 10% canary stage.
2. Argo Rollouts automatically aborts the deployment and restores the previous stable version.
3. The total failed-request rate during the experiment remains below 0.5% of all requests.
4. The test is performed with k6 generating continuous traffic throughout the rollout.
5. The rollout decision and rollback are visible in the monitoring dashboards and documented in the test results.

### Phase 4: Supply Chain Security and Policy Enforcement

**Objective:** Ensure that only trusted, scanned, and verified container images can run in the cluster.

We'll introduce:

- **Syft:** Generate Software Bill of Materials (SBOMs).
- **Cosign:** Sign container images using keyless signing.
- **Trivy:** Scan images for known vulnerabilities.
- **Kyverno:** Enforce Kubernetes admission policies and verify image signatures.

We'll also introduce External Secrets Operator to manage application secrets securely.

For the local environment, we'll configure the required secret backend. Azure Key Vault integration will be completed during the Azure phase.

**Acceptance Criteria**

1. Unsigned container images are rejected by the cluster's admission policies.
2. Images tagged `:latest` are rejected.
3. An image containing a HIGH-severity vulnerability is blocked by the CI pipeline.
4. Valid, signed images pass admission verification and can be deployed successfully.

### Phase 5: Chaos Engineering and Resilience Testing

**Objective:** Prove that the platform can withstand infrastructure and application failures rather than simply assuming it is resilient.

We'll introduce Chaos Mesh to run controlled failure experiments.

The experiments will include:

1. **Pod Termination:** Randomly terminate application pods and verify that Kubernetes restores the desired replica count.
2. **Node Drain:** Drain a Kubernetes node and observe whether the application maintains its availability.
3. **Network Latency:** Introduce 200 ms of network delay and measure the impact on application latency and SLOs.
4. **DNS Failure:** Simulate DNS resolution failures and observe how the application and its dependencies respond.

Every experiment must have:

- A clearly defined hypothesis.
- The failure scenario being introduced.
- Expected system behaviour.
- Actual observations.
- A measurable pass/fail result.
- Any corrective action required.

Example hypothesis:

"The platform should maintain its availability SLO while one of its three worker nodes is drained."

**Acceptance Criteria**

1. All four chaos experiments are successfully executed and documented.
2. Each experiment includes its hypothesis, observations, and outcome.
3. At least one genuine weakness is discovered and fixed.
4. The affected experiment is repeated to verify that the fix works.

### Phase 6: Azure Migration, Terraform, and Disaster Recovery

**Objective:** Move the proven local platform to Azure and demonstrate that the infrastructure can be provisioned, recovered, and operated reliably.

We'll use Terraform to provision the cloud infrastructure.

**Azure Infrastructure**

The Terraform implementation will include reusable modules for:

- Azure Virtual Network.
- Azure Kubernetes Service (AKS).
- Azure Container Registry (ACR).
- Azure Key Vault.
- Azure Storage Account for Terraform remote state and state locking.
- AKS workload identity.
- Azure CNI Overlay networking.

**CI/CD Security**

We'll configure GitHub Actions to authenticate to Azure through OIDC federation.

This eliminates the need to store long-lived Azure credentials or service principal secrets in GitHub.

Terraform validation will include:

- `terraform fmt`
- `terraform validate`
- TFLint
- Checkov
- Automated `terraform plan` checks on pull requests.

**Disaster Recovery**

We'll introduce Velero to back up Kubernetes resources and persistent application data to Azure Blob Storage.

The final exercise will be a complete disaster recovery game day:

1. Destroy the existing AKS cluster.
2. Recreate the infrastructure using Terraform.
3. Bootstrap Argo CD.
4. Reconcile the application and platform components from Git.
5. Restore the required application data using Velero.
6. Verify that the application is healthy and the SLOs are back within acceptable limits.

**Acceptance Criteria**

1. The entire infrastructure can be recreated using Terraform.
2. Argo CD restores the application and platform configuration from Git.
3. Velero successfully restores the required application data.
4. The measured Recovery Time Objective (RTO) is less than 30 minutes, from the start of the recovery exercise to the point where the SLOs return to healthy status.
5. Azure budget alerts are configured.
6. Compute resources are configured for cost optimisation, including overnight scale-down where supported.

### Phase 7: Documentation, Postmortem, and Portfolio Presentation

**Objective:** Turn the completed platform into a demonstrable engineering project that showcases real-world platform engineering skills.

The final deliverables will include:

**1. Blameless Postmortem**

Document the chaos experiments and disaster recovery exercise.

The postmortem should explain:

- What happened.
- What caused the failure.
- How the platform detected it.
- How the automated recovery process responded.
- What worked and what didn't.
- What improvements were implemented.

**2. Architecture Decision Records (ADRs)**

Document the reasoning behind major architectural decisions, including:

- Why Argo CD was selected for GitOps.
- Why Argo Rollouts was selected for progressive delivery.
- Why the platform uses Prometheus-based SLO analysis.
- Why Cosign and Kyverno are used for supply-chain security.
- Why Terraform and Velero are used for infrastructure provisioning and disaster recovery.

**3. Technical Documentation**

The repository should contain clear setup instructions, architecture diagrams, deployment guides, troubleshooting notes, and evidence of acceptance tests.

**4. Demo Video**

Record a walkthrough demonstrating the complete platform lifecycle:

- A developer pushes a code change.
- CI builds, scans, signs, and publishes the image.
- Argo CD detects the GitOps change.
- Argo Rollouts begins the canary deployment.
- Prometheus detects an SLO violation.
- The rollout automatically aborts and rolls back.
- Grafana shows the failure and recovery.
- The system generates a postmortem explaining the incident.

This becomes the final portfolio demonstration and a strong interview talking point: *Walk me through a platform you designed, built, tested, and operated.*

---

## 4. Getting Started: Phase 1

We'll begin entirely on a local machine. No Azure subscription or paid cloud infrastructure is required for this phase.

**Prerequisites**

- Docker
- kind
- kubectl
- Go 1.24 or later
- Make

**Initial Commands**

```bash
# Run application unit tests with the race detector
make test

# Create the local Kubernetes cluster and install
# Calico, metrics-server, and Argo CD
make cluster

# Build the application, load the image into kind,
# and deploy it for local development
make deploy
```

**Test the Application**

Forward the application service to your local machine:

```bash
kubectl -n orders port-forward svc/orders-api 8080:80
```

Create a test order:

```bash
curl -X POST localhost:8080/orders \
  -H "Content-Type: application/json" \
  -d '{"item":"garri","quantity":2}'
```

Verify that Prometheus metrics are being exposed:

```bash
curl localhost:8080/metrics | grep http_requests_total
```

**Test Failure and Recovery**

Introduce application failures:

```bash
make break
```

Restore normal application behaviour:

```bash
make heal
```

These commands will form the foundation for testing the observability, alerting, and automatic recovery mechanisms in subsequent phases.

**Enable GitOps**

Once the local setup is working:

1. Push the repository to GitHub.
2. Replace `popesurprise` in the `gitops/` configuration with your GitHub username or repository details, as appropriate.
3. Configure the required repository permissions.
4. Allow GitHub Actions to build and publish new images.
5. Let Argo CD reconcile the changes and deploy the updated application.

From this point onward, Git becomes the source of truth for application deployments.

---

## 5. Repository Structure

The repository will be organised to keep application code, infrastructure, deployment configuration, automation, and documentation separate.

```text
sentinel/
│
├── app/
│   └── orders-api/
│       ├── main.go
│       ├── handlers/
│       ├── metrics/
│       ├── tracing/
│       ├── tests/
│       └── Dockerfile
│
├── gitops/
│   ├── apps/
│   │   └── orders-api/
│   │       └── kustomization.yaml
│   │
│   └── bootstrap/
│       └── application.yaml
│
├── deploy/
│   └── kind/
│       └── cluster.yaml
│
├── infrastructure/
│   └── terraform/
│       ├── modules/
│       ├── environments/
│       └── backend/
│
├── scripts/
│   └── bootstrap.sh
│
├── .github/
│   └── workflows/
│       ├── ci.yaml
│       ├── security.yaml
│       └── gitops-update.yaml
│
├── docs/
│   ├── architecture/
│   ├── adr/
│   ├── slos/
│   ├── chaos/
│   ├── disaster-recovery/
│   └── postmortems/
│
├── Makefile
└── README.md
```

---

## 6. What Success Looks Like

At the end of this project, Sentinel should demonstrate much more than the ability to deploy an application to Kubernetes.

It should demonstrate that we can design and operate a platform that:

- Deploys applications through GitOps without direct CI access to the cluster.
- Detects reliability problems using measurable SLOs.
- Automatically stops and rolls back unhealthy releases.
- Connects metrics, traces, and logs to simplify troubleshooting.
- Enforces image security and deployment policies.
- Tests its resilience through controlled chaos experiments.
- Provisions and manages cloud infrastructure using Terraform.
- Recovers from a complete cluster failure within a measured RTO.
- Documents incidents and explains failures through blameless postmortems.

**The ultimate objective is to build a platform that doesn't just deploy applications, but can also detect when something goes wrong, respond automatically, recover safely, and explain what happened.**

That's Sentinel.