# Build, test, and lint for Almanac. Tools come from mise.toml: run `mise install` once.

# Database tests start PostgreSQL through podman.
export DOCKER_HOST ?= unix:///run/user/$(shell id -u)/podman/podman.sock
export TESTCONTAINERS_RYUK_DISABLED ?= true

VERSION_PKG := github.com/ivy/almanac/version
LDFLAGS := -X $(VERSION_PKG).Version=$(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# Specs are Ginkgo. Labels pick the slower suites: db needs PostgreSQL through
# podman, sandbox needs podman and the claude CLI, e2e runs the binaries.
GINKGO := ginkgo -r -p --randomize-all --fail-on-pending --keep-going --silence-skips --no-color --skip-package=spikes,contrib,testdata

# GitHub's events are generated from github/events/projection.toml. lint fails if the
# committed events.go is not what the generator writes now.
EVENTGEN := go run ./tools/eventgen -spec specs/github/api.github.com.json -projection github/events/projection.toml -out github/events/events.go

.PHONY: all build package generate lint test test-db test-sandbox test-e2e check-public verify-units check-isolated-demo check clean

all: build

build:
	go build -ldflags "$(LDFLAGS)" ./...

# Release binaries in dist/, for docs/deploying.md.
package:
	mkdir -p dist
	go build -ldflags "$(LDFLAGS)" -o dist/ ./cmd/almanac-broker ./almanacs/renovate/cmd/almanac-renovate

generate:
	go generate ./...

# Generated queries must match their SQL (sqlc diff), and generated events their
# projection. hostilevet is the taint analyzer.
lint:
	@for config in $$(git ls-files '*sqlc.yaml'); do sqlc diff -f $$config || { echo "$$config: generated queries are stale; run make generate" >&2; exit 1; }; done
	$(EVENTGEN) -check
	go vet ./...
	golangci-lint run ./...
	@if [ -d tools/hostilevet ]; then go build -o bin/hostilevet ./tools/hostilevet && go vet -vettool=$(CURDIR)/bin/hostilevet ./...; fi

# hostilevet's specs load packages with the module proxy off, so every module must be here first.
test:
	go mod download
	$(GINKGO) --label-filter='!db && !sandbox && !e2e'

# The conformance suite and every workflow test, against a real PostgreSQL.
test-db:
	$(GINKGO) --label-filter='db'

# Isolation, proved with real Podman and the real CLI against a stub model. No model is called.
test-sandbox:
	podman build -q -t localhost/almanac-fixer:test images/fixer
	$(GINKGO) --label-filter='sandbox'

# The broker and almanac-renovate binaries as processes, on PostgreSQL, with the real claude
# CLI against a stub model and Podman. The specs build the binaries.
test-e2e:
	podman build -q -t localhost/almanac-fixer:test images/fixer
	$(GINKGO) --label-filter='e2e'

check-public:
	tools/check-public.sh

verify-units:
	tools/verify-units.sh

# The optional synthetic demo.
check-isolated-demo:
	python -m unittest discover -s contrib/isolated-demo -p 'test_*.py'
	for script in contrib/isolated-demo/*.sh contrib/isolated-demo/runtime/*.sh contrib/isolated-demo/runtime/almanac-bootstrap contrib/isolated-demo/runtime/nested-runtime-setup contrib/isolated-demo/runtime/start-private-runtime; do bash -n "$$script" || exit; done

# The gate. A change is not done until this passes.
check: lint test test-db test-sandbox test-e2e check-public verify-units check-isolated-demo

clean:
	go clean
