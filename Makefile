.PHONY: build test cover lint

build:
	go build -o bin/arbitrage ./cmd/arbitrage

test:
	go test -race ./...

cover:
	go test -coverprofile=coverage.out ./internal/... && go tool cover -func=coverage.out | tail -1

lint:
	test -z "$$(gofmt -l .)" && go vet ./...
