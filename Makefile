APP := app/orders-api
IMG ?= orders-api:local

.PHONY: test run image cluster load deploy loadtest break heal down

test:      ## unit tests with race detector
	cd $(APP) && go vet ./... && go test -race -count=1 ./...

run:       ## run locally on :8080
	cd $(APP) && go run .

image:     ## build container
	docker build -t $(IMG) --build-arg VERSION=local $(APP)

cluster:   ## kind + Calico + Argo CD
	./scripts/bootstrap.sh

load: image ## side-load local image into kind (no registry needed)
	kind load docker-image $(IMG) --name sentinel

deploy: load ## quick local deploy, bypassing GitOps (dev loop only)
	kubectl kustomize gitops/apps/orders-api | sed 's#ghcr.io/popesurprise/orders-api:dev#$(IMG)#' | kubectl apply -f -
	kubectl -n orders rollout status deploy/orders-api

loadtest:  ## steady traffic (needs: kubectl port-forward -n orders svc/orders-api 8080:80)
	while true; do curl -s -o /dev/null -X POST localhost:8080/orders -d '{"item":"garri","quantity":1}'; curl -s -o /dev/null localhost:8080/orders; done

break:     ## inject 20% errors + 300ms latency on one pod
	curl -s -X PUT localhost:8080/admin/faults -d '{"error_rate":0.2,"latency_ms":300}'

heal:
	curl -s -X PUT localhost:8080/admin/faults -d '{"error_rate":0,"latency_ms":0}'

down:
	kind delete cluster --name sentinel
