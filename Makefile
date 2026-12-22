TOOL = go tool -modfile=tools/go.mod

.PHONY: check generate fmt vet lint test build stale web

# Everything CI runs. Works the same on Linux and macOS.
check: generate fmt vet lint test build

generate:
	$(TOOL) templ generate -log-level error
	$(TOOL) sqlc generate

fmt:
	@out="$$(gofmt -l cmd internal test)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...

lint:
	$(TOOL) staticcheck ./...

test:
	go test -timeout 5m ./...

build:
	CGO_ENABLED=0 go build -trimpath -o bin/outcast ./cmd/outcast

# Bundles the diff view. Needs Node 22 or later; the result is committed.
web:
	cd web && npm ci --ignore-scripts --no-audit --no-fund && npm run -s build

# Fails when committed generated code does not match its sources.
stale: generate
	git diff --exit-code
	@new="$$(git ls-files --others --exclude-standard)"; if [ -n "$$new" ]; then echo "uncommitted generated files:"; echo "$$new"; exit 1; fi
