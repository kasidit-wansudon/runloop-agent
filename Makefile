.PHONY: build example serve test lint web clean

# One binary, the dashboard is inside.
build:
	go build -o bin/runloop ./cmd/runloop

# An agent that runs without an API key.
example: build
	./bin/runloop run --workspace examples/workspace examples/agents/log-triage.yaml "Check the log of last night"

serve: build
	./bin/runloop serve --agents examples/agents --workspace examples/workspace

test:
	go vet ./...
	go test -race ./...

lint:
	golangci-lint run ./...

# Builds the dashboard into internal/web/static, needs Node 22.18 or newer.
web:
	cd web && npm ci && npm test && npm run build

clean:
	rm -rf bin
