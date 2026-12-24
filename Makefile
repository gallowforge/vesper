# make            build the UI, then the binary with the UI inside
# make test       Go and UI tests
# make release    static binaries for linux/amd64 and linux/arm64 in dist/
# make pages      the live demo as a static site in pages/ (the generator as WebAssembly)
# make verify     everything CI runs that needs no root: format, vet, tests, lint, both builds, the demo's parity, the secret scan
# make shots      the README images, captured from the running demo (docs/readme/src/shots.mjs)
# make mutation   the mutation run: small changes to the code under internal/, each of which a test must notice
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
export CGO_ENABLED = 0
# The tool for `make mutation`, at one version. It is built into bin/ and is no dependency of the module.
GREMLINS := github.com/go-gremlins/gremlins/cmd/gremlins@v0.10.1
# The score under which `make mutation` fails.
MUTATION_FLOOR ?= 95

.PHONY: all ui build test verify e2e release clean demo pages shots mutation

all: build

ui:
	cd web && npm ci --no-audit --no-fund && npm run build

build: ui
	go build -trimpath -ldflags '$(LDFLAGS)' -o bin/vesper ./cmd/vesper

test:
	go vet ./...
	CGO_ENABLED=1 go test -race ./...    # the race detector needs cgo; builds stay static
	cd web && npm run typecheck && npm test

# Everything .github/workflows/ci.yml runs, in the same order, apart from the
# two steps that need root: the unit files' check and the end-to-end test
# (`make e2e`, on a machine where Vesper is not installed).
verify:
	cd web && npm ci --no-audit --no-fund && npm run typecheck && npm test && npm run build
	@test -z "$$(gofmt -l .)" || { echo "gofmt would change:"; gofmt -l .; exit 1; }
	go vet ./...
	CGO_ENABLED=1 go test -race -count=1 ./...
	shellcheck -S warning scripts/*.sh
	GOOS=linux GOARCH=amd64 go build -trimpath -o bin/vesper ./cmd/vesper
	GOOS=linux GOARCH=arm64 go build -trimpath -o bin/vesper-arm64 ./cmd/vesper
	$(MAKE) pages
	node scripts/wasm-parity.mjs pages bin/vesper
	@if grep -rqE 'vesperDemo|demo\.wasm' internal/web/ui/dist; then echo "the UI inside the binary carries demo code" >&2; exit 1; fi
	@if command -v gitleaks >/dev/null; then gitleaks git --no-banner --redact .; else echo "gitleaks is not installed: the secret scan was skipped"; fi
	@echo "verify: everything passed"

e2e: build
	sudo scripts/e2e.sh bin/vesper

# The README images are straight captures of `vesper demo`; this takes them again.
shots: build
	cd docs/readme/src && npm ci --no-audit --no-fund
	node docs/readme/src/shots.mjs

demo: build
	bin/vesper demo

# The UI on its own, with the generator behind `vesper demo` where the server
# would be. wasm_exec.js is Go's loader and has to come from the Go that built it.
pages:
	cd web && npm ci --no-audit --no-fund && VERSION=$(VERSION) npm run build:pages
	GOOS=js GOARCH=wasm go build -trimpath -ldflags '-s -w' -o pages/demo.wasm ./cmd/vesper-wasm
	cp "$$(go env GOROOT)/lib/wasm/wasm_exec.js" pages/wasm_exec.js

release: ui
	mkdir -p dist
	GOOS=linux GOARCH=amd64 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/vesper-linux-amd64 ./cmd/vesper
	GOOS=linux GOARCH=arm64 go build -trimpath -ldflags '$(LDFLAGS)' -o dist/vesper-linux-arm64 ./cmd/vesper
	cd dist && sha256sum vesper-linux-* > SHA256SUMS

# Changes the code in one small way at a time and runs the tests of the changed package against
# each change. It takes three to four minutes and belongs to no other target; it is a workflow of its own
# in CI. A change can make a loop that never ends, so each run of the tests is stopped after two
# minutes at most and when it holds more than 1 GB of memory. docs/mutation-testing.md has the
# last result and every change that is left.
mutation:
	GOBIN="$(CURDIR)/bin" go install $(GREMLINS)
	GOMEMLIMIT=1GiB nice -n 10 bin/gremlins unleash --workers 3 \
		--timeout-coefficient 5 --timeout-min 30s --timeout-max 2m --test-memory-limit 1G \
		--threshold-efficacy $(MUTATION_FLOOR) \
		--exclude-files 'demo/' --exclude-files 'ui/ui\.go' \
		--output bin/mutation.json ./internal

clean:
	rm -rf bin dist pages internal/web/ui/dist/assets internal/web/ui/dist/index.html internal/web/ui/dist/favicon.svg
