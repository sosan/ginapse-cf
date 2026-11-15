.PHONY: build test lint tidy clean schema-check

build: schema-check
	go build ./...

bin/ginapse: schema-check
	CGO_ENABLED=0 go build -o bin/ginapse ./cmd/ginapse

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
