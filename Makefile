VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w \
	-X github.com/gempir/agenthold/internal/version.Version=$(VERSION) \
	-X github.com/gempir/agenthold/internal/version.Commit=$(COMMIT)
GO ?= go
BUN ?= bun

export CGO_ENABLED := 0
# Without -trimpath the checkout's path is part of every build cache key, so each new git worktree
# recompiles every package.
export GOFLAGS ?= -trimpath

.PHONY: all build build-go web web-deps test test-go test-go-race test-web test-guest lint lint-go lint-web fmt dev dev-vm dev-vm-shell dev-vm-delete guest-kernel guest-base guest-harnesses runtime clean generate gen-sql gen-go-api gen-api

all: build
build: web build-go

build-go:
	$(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/agenthold ./cmd/agenthold

web-deps:
	cd web && $(BUN) install --frozen-lockfile
web: web-deps
	cd web && $(BUN) run build

test: test-go test-web
# -trimpath keeps the checkout's path out of Go's cache keys, so every worktree (and the demo's
# per-commit build checkout) reuses compiled packages and test results of unchanged code.
test-go:
	$(GO) test -trimpath -vet=off ./...
test-go-race:
	CGO_ENABLED=1 $(GO) test -trimpath -vet=off -race ./...
test-web: web-deps
	cd web && $(BUN) run test

lint: lint-go lint-web
lint-go:
	golangci-lint run ./...
lint-web: web-deps
	cd web && $(BUN) run lint
fmt:
	golangci-lint fmt ./...
	cd web && $(BUN) run format

# These scripts run natively on Linux and re-execute in the Lima VM on macOS.
guest-kernel:
	./scripts/guest/build-kernel.sh
guest-base:
	./scripts/guest/build-rootfs.sh
guest-harnesses:
	./scripts/guest/build-harnesses.sh
test-guest:
	./scripts/guest/boot-test.sh
runtime:
	./scripts/guest/fetch-runtime.sh

# On macOS, build the embedded web UI locally, then run the native Linux server
# as root inside the VM. Guest artifacts can be built once with the targets above.
dev: web dev-vm
	limactl shell --workdir "$(CURDIR)" agenthold -- bash -c 'test -x build/runtime/firecracker && test -x build/runtime/jailer && test -f build/guest/arm64/vmlinux-6.1.188-agenthold && test -f build/guest/arm64/base-arm64.ext4 || { echo "Run make runtime guest-kernel guest-base first" >&2; exit 1; }; go install github.com/air-verse/air@v1.67.4 && exec sudo env "PATH=$$PATH" AGENTHOLD_CONFIG=deploy/dev/agenthold.yaml "$$(go env GOPATH)/bin/air" -c .air.toml'

dev-vm:
	@command -v limactl >/dev/null || { echo 'limactl not found: brew install lima' >&2; exit 1; }
	@limactl list -q 2>/dev/null | grep -qx agenthold || \
		limactl create --tty=false --name=agenthold --mount-only '$(CURDIR):w' deploy/dev/lima.yaml
	@limactl list --format '{{.Status}}' agenthold 2>/dev/null | grep -qx Running || limactl start agenthold
dev-vm-shell: dev-vm
	limactl shell --workdir '$(CURDIR)' agenthold
dev-vm-delete:
	limactl delete --force agenthold

clean:
	rm -rf bin tmp web/node_modules
	find web/dist -mindepth 1 ! -name .gitkeep -delete

SQLC_VERSION := v1.31.1
SQLC ?= CGO_ENABLED=1 $(GO) run github.com/sqlc-dev/sqlc/cmd/sqlc@$(SQLC_VERSION)
OAPI_CODEGEN ?= $(GO) tool oapi-codegen
generate: gen-sql gen-go-api gen-api
gen-sql:
	$(SQLC) generate
gen-go-api:
	cd internal/api/gen && $(OAPI_CODEGEN) -config oapi.yaml ../../../api/openapi.yaml
gen-api: web-deps
	cd web && $(BUN) run gen:api
