VERSION    ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT     ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS    := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.buildTime=$(BUILD_TIME)
GOFLAGS    := -trimpath
TMPDIR     := $(CURDIR)/.tmp
export TMPDIR

.PHONY: build test vet clean dist

$(TMPDIR):
	mkdir -p $(TMPDIR)

build: | $(TMPDIR)
	go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o bin/ftpup ./cmd/ftpup

test: | $(TMPDIR)
	go test ./...

vet: | $(TMPDIR)
	go vet ./...

clean:
	rm -rf bin dist

dist: clean | $(TMPDIR)
	mkdir -p dist
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/ftpup_$(VERSION)_windows_amd64.exe ./cmd/ftpup
	CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/ftpup_$(VERSION)_linux_amd64 ./cmd/ftpup
	CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build $(GOFLAGS) -ldflags "$(LDFLAGS)" -o dist/ftpup_$(VERSION)_linux_arm64 ./cmd/ftpup
