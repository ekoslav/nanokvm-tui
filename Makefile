GO ?= $(shell command -v go 2>/dev/null || echo $(HOME)/.local/go/bin/go)
BINARY := nanokvm
HOST ?= root@nanokvm

.PHONY: all build build-local test clean deploy

all: build

build:
	CGO_ENABLED=0 GOOS=linux GOARCH=riscv64 $(GO) build -trimpath -ldflags="-s -w" -o $(BINARY) .

build-local:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags="-s -w" -o $(BINARY).local .

test:
	$(GO) test ./...

clean:
	rm -f $(BINARY) $(BINARY).local

deploy: build
	scp $(BINARY) $(HOST):/usr/local/bin/$(BINARY).new
	ssh $(HOST) "chmod 0755 /usr/local/bin/$(BINARY).new && mv -f /usr/local/bin/$(BINARY).new /usr/local/bin/$(BINARY)"
