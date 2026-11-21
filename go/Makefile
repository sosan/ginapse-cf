.PHONY: build test lint tidy clean schema-check release

build: schema-check
	go build ./...

bin/ginapse: schema-check
	CGO_ENABLED=0 go build -o bin/ginapse ./cmd/ginapse

# release — cross-compiled static binaries into dist/ (CGO off: pure-Go
# sqlite driver + fastembed ONNX runtime, no libc dependency).
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
PLATFORMS ?= linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64

release: schema-check
	@mkdir -p dist
	@for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; \
		out=dist/ginapse-$(VERSION)-$$os-$$arch; \
		if [ "$$os" = windows ]; then out=$$out.exe; fi; \
		echo "→ $$out"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build \
			-ldflags "-s -w -X main.version=$(VERSION)" \
			-o $$out ./cmd/ginapse || exit 1; \
	done
	@cd dist && sha256sum ginapse-$(VERSION)-* > SHA256SUMS
	@echo "done — dist/SHA256SUMS"

test:
	go test ./...

lint:
	golangci-lint run

tidy:
	go mod tidy

schema-check:
	@diff -u ../migrations/001_init.sql internal/store/001_init.sql >/dev/null 2>&1 \
		|| { echo "✗ schema drift: go/internal/store/001_init.sql differs from migrations/001_init.sql — re-copy before editing."; exit 1; }

clean:
	rm -rf bin
