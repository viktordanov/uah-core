.PHONY: build test check openai-check openai-update

build:
	go build -trimpath -o bin/uah-core-runner ./cmd/uah-core-runner
	go build -trimpath -o bin/uagent ./cmd/uagent

test:
	go test -race ./...

check:
	go vet ./...
	@test -z "$$(gofmt -l cmd harness internal run)" || { gofmt -l cmd harness internal run; exit 1; }

openai-check:
	sh internal/openaiapi/check.sh check

openai-update:
	sh internal/openaiapi/check.sh update
