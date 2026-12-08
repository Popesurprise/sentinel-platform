APP := app/orders-api
ERR ?= 0.5
LAT ?= 300

.PHONY: help test slo-test slo-gen image cluster pin-chart break heal status prom grafana alerts argocd down

help:      ## list targets
	@grep -E '^[a-z-]+:.*##' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'

test:      ## Go unit tests with race detector
	cd $(APP) && go vet ./... && go test -race -count=1 ./...

slo-gen:   ## regenerate SLO rules + dashboard from tools/gen_slo.py
	python3 tools/gen_slo.py gitops/apps/orders-api

slo-test:  ## validate + unit-test alert rules (needs promtool or docker)
	@if command -v promtool >/dev/null; then \
	  promtool check rules tests/slo-rules.yaml && promtool test rules tests/slo_test.yaml; \
	else \
	  docker run --rm -v "$(CURDIR)/tests:/t" --entrypoint promtool prom/prometheus:v3.5.0 check rules /t/slo-rules.yaml && \
	  docker run --rm -v "$(CURDIR)/tests:/t" --entrypoint promtool prom/prometheus:v3.5.0 test rules /t/slo_test.yaml; \
	fi

image:     ## build container locally
	docker build -t orders-api:local --build-arg VERSION=local $(APP)

cluster:   ## kind + Calico + metrics-server + Argo CD + root app
	./scripts/bootstrap.sh

pin-chart: ## pin kube-prometheus-stack to the latest published chart version
	@V=$$(curl -s https://artifacthub.io/api/v1/packages/helm/prometheus-community/kube-prometheus-stack \
	  | python3 -c 'import json,sys; print(json.load(sys.stdin)["version"])'); \
	  test -n "$$V" || { echo "could not look up chart version"; exit 1; }; \
	  sed -i -E "s/targetRevision: (CHART_VERSION|[0-9]+\.[0-9]+\.[0-9]+)( *# pinned.*)?$$/targetRevision: $$V      # pinned by: make pin-chart/" gitops/bootstrap/monitoring-app.yaml; \
	  grep -n targetRevision gitops/bootstrap/monitoring-app.yaml | head -1

break:     ## inject faults on ALL pods (ERR=0.5 LAT=300 by default)
	./scripts/faults.sh $(ERR) $(LAT)

heal:      ## clear faults on all pods
	./scripts/faults.sh 0 0

status:    ## Argo CD apps + SLO alert state
	@kubectl -n argocd get applications
	@echo; kubectl -n orders get pods -o wide

prom:      ## Prometheus UI  -> http://localhost:9090
	kubectl -n monitoring port-forward svc/kps-prometheus 9090:9090

grafana:   ## Grafana UI     -> http://localhost:3000 (admin / sentinel-admin)
	kubectl -n monitoring port-forward svc/grafana 3000:80

alerts:    ## Alertmanager   -> http://localhost:9093
	kubectl -n monitoring port-forward svc/kps-alertmanager 9093:9093

argocd:    ## Argo CD UI     -> https://localhost:8443
	kubectl -n argocd port-forward svc/argocd-server 8443:443

down:      ## delete the cluster
	kind delete cluster --name sentinel
