VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS    := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.buildTime=$(BUILD_TIME)
GOFLAGS    := -trimpath
TMPDIR     := $(CURDIR)/.tmp
export TMPDIR

.PHONY: build test vet fmt-check cross scratch-check check clean dist

$(TMPDIR):
	mkdir -p $(TMPDIR)

build: | $(TMPDIR)
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o bin/ftpup ./cmd/ftpup

test: | $(TMPDIR)
	go test ./...

vet: | $(TMPDIR)
	go vet ./...

fmt-check:
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt reported unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

# Red line: zero-cgo three-platform cross build (ADR-0004 / ADR-0005).
cross: | $(TMPDIR)
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(GOFLAGS) -o $(TMPDIR)/ftpup-windows-amd64.exe ./cmd/ftpup
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(GOFLAGS) -o $(TMPDIR)/ftpup-linux-amd64 ./cmd/ftpup
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build $(GOFLAGS) -o $(TMPDIR)/ftpup-linux-arm64 ./cmd/ftpup

scratch-check:
	./scripts/check-scratch.sh

# Local mirror of the CI gate: one command to know "green".
check: fmt-check vet test cross scratch-check

clean:
	rm -rf bin dist

dist: clean | $(TMPDIR)
	mkdir -p dist
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/ftpup_$(VERSION)_windows_amd64.exe ./cmd/ftpup
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/ftpup_$(VERSION)_linux_amd64 ./cmd/ftpup
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/ftpup_$(VERSION)_linux_arm64 ./cmd/ftpup
