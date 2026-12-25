# Go toolchain: system go if present, else the sibling local-switch toolchain.
GO := $(shell command -v go 2>/dev/null || echo ../local-model-gateway/.build/go/bin/go)
export GOPATH := $(CURDIR)/.build/modules
export GOCACHE := $(CURDIR)/.build/cache

.PHONY: build test vet fmt clean

build:
	$(GO) build -o bin/llama-trunk ./src

test:
	$(GO) test ./src

vet:
	$(GO) vet ./src

fmt:
	$(GO) fmt ./src

clean:
	rm -rf bin .build