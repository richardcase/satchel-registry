export PATH := $(HOME)/.local/share/mise/shims:$(PATH)

.PHONY: tools test lint fmt build index serve tidy-check

tools:
	mise install

test:
	go test -race -cover ./...

lint:
	golangci-lint run

fmt:
	golangci-lint fmt

build:
	go build -o indexer ./cmd/indexer

index:
	go run ./cmd/indexer -sources sources.toml -blocklist blocklist.toml -out dist

serve:
	python3 -m http.server 8080 --directory dist

tidy-check:
	go mod tidy
	git diff --exit-code -- go.mod go.sum
