# orders-api SLOs

| SLO | SLI (good events / valid events) | Target | Error budget (30 days) |
|---|---|---|---|
| Availability | requests to `/orders` that did **not** return 5xx | 99.5 % | 0.5 % of requests (~3.6 h of total outage) |
| Latency | requests to `/orders` served in **≤ 250 ms** | 95 % | 5 % of requests may be slower |

Source of truth: `tools/gen_slo.py`. It generates `gitops/apps/orders-api/monitoring.yaml`
(ServiceMonitor + PrometheusRule), `dashboard.yaml` (Grafana) and `tests/slo-rules.yaml` (for promtool).
Change the generator, run `make slo-gen`, and commit. CI fails if generated files are stale.

## Burn rate

**Burn rate** = how fast the budget is being spent relative to plan.
`1x` spends exactly the budget over 30 days. `14.4x` spends 2 % of the monthly budget in 1 hour (the whole budget in ~50 h).

| Alert | Long window | Short window | Burn | Severity | Meaning |
|---|---|---|---|---|---|
| `...FastBurn` | 1 h | 5 m | 14.4x | page | Wake someone up now |
| `...SlowBurn` | 6 h | 30 m | 6x | ticket | Fix this working day |

**Why two windows?** The long window proves the problem is significant (not a blip).
The short window proves it is *still happening*, so the alert resolves within ~5 minutes of a fix
instead of staying red for an hour.

## Detection time is a function of severity

Time until the 1 h window crosses the threshold ≈ `window × threshold / actual_error_ratio`.

| Actual error ratio | Availability page fires after | Notes |
|---|---|---|
| 100 % (full outage) | ~4.5 min | `OrdersAPIDown` may fire first |
| 50 % (`make break`) | ~9–10 min | Phase 2 acceptance test |
| 20 % | ~22 min | |
| 7 % | never pages | Slow-burn ticket instead (needs 6 h window over 3 %) |

Latency has a 10× bigger budget (5 %), so its page threshold is 72 % slow requests.
Even with *every* request slow, the latency page needs ~45 min. That is by design:
a 95 % target tolerates more slowness than a 99.5 % target tolerates errors.

These numbers are verified by unit tests in `tests/slo_test.yaml` (`make slo-test`).
