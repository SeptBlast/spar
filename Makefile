.PHONY: test lint envtest-assets test-envtest test-e2e perf web dev build

test:
	go test ./internal/...

lint:
	golangci-lint run ./...

ENVTEST_PKG := sigs.k8s.io/controller-runtime/tools/setup-envtest@v0.25.2
ENVTEST_K8S := 1.37.x

envtest-assets:
	@go run $(ENVTEST_PKG) use $(ENVTEST_K8S) -p path

test-envtest:
	KUBEBUILDER_ASSETS="$$(go run $(ENVTEST_PKG) use $(ENVTEST_K8S) -p path)" go test -tags envtest -count=1 -timeout 10m ./test/envtest/...

test-e2e:
	go test -tags e2e ./test/e2e/...

perf:
	KUBEBUILDER_ASSETS="$$(go run $(ENVTEST_PKG) use $(ENVTEST_K8S) -p path)" go test -tags "envtest perf" -count=1 -timeout 20m -run Perf -v ./test/envtest/...

web:
	npm --prefix web ci && npm --prefix web run build

dev:
	cd cmd/spar && wails dev

build:
	cd cmd/spar && wails build
