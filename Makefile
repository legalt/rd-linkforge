.DEFAULT_GOAL := check

.PHONY: check
check: vet lint test ## Run every gate CI runs

BIN_DIR := bin
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build
build: ## Compile all packages and write bin/linkforged and bin/linkctl
	go build ./...
	cd pkg && go build ./...
	go build -o $(BIN_DIR)/linkforged ./cmd/linkforged
	go build -ldflags "-X main.version=$(VERSION)" -o $(BIN_DIR)/linkctl ./cmd/linkctl

.PHONY: up down build-images
up: ## Build images and start the Docker Compose stack
	docker compose up -d --build --wait

down: ## Stop and remove Docker Compose containers and networks
	docker compose down

build-images: ## Build Docker Compose images without starting containers
	docker compose build

.PHONY: clean
clean:
	rm -rf $(BIN_DIR)

.PHONY: test
test: ## Run tests with the race detector
	go test -race ./...
	cd pkg && go test -race ./...

.PHONY: cover
cover: ## Report test coverage
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

.PHONY: bench
bench: ## Run benchmarks
	cd pkg && go test -run '^$$' -bench . -benchmem ./...

LOAD_URL ?= http://localhost:8080
LOAD_RATE ?= 5000
LOAD_DURATION ?= 30s
LOAD_REPORT ?= $(BIN_DIR)/loadtest-summary.json

.PHONY: loadtest
loadtest: ## Load-test redirects on the running stack with k6: 5,000 RPS for 30 s
	@mkdir -p $(dir $(LOAD_REPORT))
	k6 run -e BASE_URL=$(LOAD_URL) -e RATE=$(LOAD_RATE) -e DURATION=$(LOAD_DURATION) \
		--summary-export $(LOAD_REPORT) tests/load/redirect.js

# PROFILE is cpu or any named profile: heap, allocs, goroutine, block, mutex.
PROFILE ?= cpu
PROFILE_SECONDS ?= 30
PPROF_ADDR ?= localhost:6060
PPROF_FLAGS ?= -http=:
profile_path = $(if $(filter cpu,$(PROFILE)),profile?seconds=$(PROFILE_SECONDS),$(PROFILE))

.PHONY: profile
profile: ## Profile the running app: make profile [PROFILE=heap] [PROFILE_SECONDS=30]
	go tool pprof $(PPROF_FLAGS) 'http://$(PPROF_ADDR)/debug/pprof/$(profile_path)'

.PHONY: vet
vet: ## Run go vet
	go vet ./...
	cd pkg && go vet ./...

.PHONY: lint
lint: ## Run golangci-lint (install: brew install golangci-lint)
	golangci-lint run
	cd pkg && golangci-lint run

.PHONY: tidy
tidy: ## Tidy every module in the workspace
	go mod tidy
	cd pkg && go mod tidy
	go work sync

.PHONY: help
help: ## List targets
	@grep -hE '^[a-z-]+:.*?## ' $(MAKEFILE_LIST) | awk -F':.*?## ' '{printf "  %-12s %s\n", $$1, $$2}'
