.PHONY: build test lint fmt run

build:
	go build -o bin/diana ./cmd/diana

test:
	go test ./...

lint:
	test -z "$$(gofmt -l .)"
	go vet ./...

fmt:
	gofmt -w .

run:
	go run ./cmd/diana