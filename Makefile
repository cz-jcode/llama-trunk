GO ?= go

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
