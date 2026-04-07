.PHONY: build run test lint fmt docker-build docker-up clean

# Build the agent binary
build:
	go build -ldflags="-w -s" -o bin/agent ./cmd/agent

# Run locally (requires Redis + Postgres)
run: build
	./bin/agent

# Run all tests
test:
	go test -v -race ./...

# Run tests with coverage
test-cover:
	go test -coverprofile=coverage.out ./...
	go tool cover -html=coverage.out -o coverage.html

# Run linter
lint:
	golangci-lint run ./...

# Format code
fmt:
	gofmt -w .
	goimports -w .

# Build Docker image
docker-build:
	docker build -t tasklet-agent:latest .

# Start full stack with Docker Compose
docker-up:
	docker-compose -f deploy/docker/docker-compose.yml up -d

# Stop Docker Compose stack
docker-down:
	docker-compose -f deploy/docker/docker-compose.yml down

# Clean build artifacts
clean:
	rm -rf bin/ coverage.out coverage.html
