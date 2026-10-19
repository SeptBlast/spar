.PHONY: test lint envtest-assets test-envtest test-e2e perf web dev build

test:
	go test ./internal/...

lint:
	golangci-lint run ./...

envtest-assets:
	go run sigs.k8s.io/controller-runtime/tools/setup-envtest@latest use -p path

test-envtest:
	KUBEBUILDER_ASSETS="$$(go run sigs.k8s.io/controller-runtime/tools/setup-envtest@latest use -p path)" go test -tags envtest ./internal/...

test-e2e:
	go test -tags e2e ./test/e2e/...

perf:
	go test -tags perf -run Perf -bench . ./internal/...

web:
	npm --prefix web ci && npm --prefix web run build

dev:
	cd cmd/spar && wails dev

build:
	cd cmd/spar && wails build
