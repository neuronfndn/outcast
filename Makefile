TOOL = go tool -modfile=tools/go.mod

.PHONY: check generate fmt vet lint test build install clients release sign publish stale web

# Everything CI runs. Works the same on Linux and macOS.
check: generate fmt vet lint test build

generate:
	$(TOOL) templ generate -log-level error
	$(TOOL) sqlc generate

fmt:
	@out="$$(gofmt -l cmd deploy internal test)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

vet:
	go vet ./...
	GOOS=windows go vet ./cmd/outcast ./internal/cli

lint:
	$(TOOL) staticcheck ./...

test:
	go test -timeout 5m ./...

build:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/cast ./cmd/outcast

# The program for people, on this machine. It also gets the short name oc,
# unless that is taken, for example by OpenShift.
PREFIX ?= $(HOME)/.local
install:
	CGO_ENABLED=0 go build -trimpath -o bin/ ./cmd/outcast
	install -d "$(PREFIX)/bin"
	install -m 755 bin/outcast "$(PREFIX)/bin/outcast"
	@if ! command -v oc >/dev/null && ! [ -e "$(PREFIX)/bin/oc" ]; then ln -s outcast "$(PREFIX)/bin/oc"; echo "oc is short for outcast"; fi

# The same program for every system, to hand out.
clients:
	@for t in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64 windows/arm64 windows/amd64; do \
		o=$${t%/*}; a=$${t#*/}; x=; [ $$o = windows ] && x=.exe; \
		CGO_ENABLED=0 GOOS=$$o GOARCH=$$a go build -trimpath -ldflags=-s -o bin/clients/outcast-$$o-$$a$$x ./cmd/outcast || exit 1; \
	done; ls -l bin/clients

# Downloads and npm packages in bin/release. Publishes nothing.
release:
	deploy/release.sh "$(VERSION)"

# Signs what release made, so that Casts accept it as an update.
KEY ?= $(HOME)/.ssh/outcast-release
sign:
	go run ./deploy/sign "$(VERSION)" "$(KEY)"

# Puts it on npm. This cannot be undone.
publish: sign
	deploy/publish.sh "$(VERSION)"

# Bundles the diff view. Needs Node 22 or later; the result is committed.
web:
	cd web && npm ci --ignore-scripts --no-audit --no-fund && npm run -s build

# Fails when committed generated code does not match its sources.
stale: generate
	git diff --exit-code
	@new="$$(git ls-files --others --exclude-standard)"; if [ -n "$$new" ]; then echo "uncommitted generated files:"; echo "$$new"; exit 1; fi
