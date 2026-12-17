.PHONY: build test check

build:
	go build -trimpath -o bin/uah-core-runner ./cmd/uah-core-runner
	go build -trimpath -o bin/uagent ./cmd/uagent

test:
	go test -race ./...

check:
	go vet ./...
	@test -z "$$(gofmt -l cmd harness internal run)" || { gofmt -l cmd harness internal run; exit 1; }
