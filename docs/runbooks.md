# Runbooks

Each alert links here. A runbook answers: *what is broken for users, how do I confirm it, what do I do first.*

## OrdersAPIAvailabilityFastBurn
**User impact:** a meaningful share of order requests is failing with 5xx. At this rate the 30-day budget lasts ~2 days.
1. Grafana → *Sentinel / orders-api SLOs* → "Requests by status code": is it all pods or one? (`sum by (pod)`)
2. Did something just ship? `kubectl -n argocd get app orders-api` and check the image tag / Git history.
   If a deploy started it: **roll back first, debug second.** `git revert` the image-tag commit and Argo CD syncs it.
3. Fault injection left on? `make heal`.
4. Pods restarting or OOM-killed? `kubectl -n orders get pods`, `kubectl -n orders describe pod <pod>`.

## OrdersAPIAvailabilitySlowBurn
**User impact:** low-level but persistent errors. Not urgent, but the budget will run out this month.
Look for a single bad pod, a dependency timing out, or a recent change with a small error rate. Open a ticket.

## OrdersAPILatencyFastBurn
**User impact:** most requests are slower than 250 ms.
1. "Latency percentiles" panel: p50 vs p99. If both rose, it is systemic (CPU throttling, deploy). If only p99, it is a subset.
2. CPU throttling? `kubectl -n orders top pods` vs requests/limits. Is HPA at max replicas?
3. Injected latency? `make heal`.

## OrdersAPILatencySlowBurn
Persistent mild slowness. Check resource requests, recent changes, noisy neighbours on the node.

## OrdersAPIDown
**Prometheus cannot scrape any orders-api pod.** Either the service is down or monitoring is broken. Either way the SLO alerts are blind.
1. `kubectl -n orders get pods,endpoints`
2. Prometheus UI → Status → Targets → `serviceMonitor/orders/orders-api`. A target that is "down" with a timeout usually means a NetworkPolicy change.
3. `kubectl -n argocd get app orders-api monitoring`
