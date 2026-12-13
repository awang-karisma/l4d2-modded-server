# Names and paths shared with Dockerfile / docker-compose.yml.
BINARY       := l4d2-panel
PANEL_DIR    := panel
FRONTEND_DIR := $(PANEL_DIR)/frontend
CMD_PKG      := ./cmd/$(BINARY)
WEB_DIST     := $(PANEL_DIR)/internal/panel/web/dist
BIN_DIR      := bin
BIN          := $(BIN_DIR)/$(BINARY)
SERVICE      := l4d2

# Local (non-Docker) runtime state; game dirs are placeholders, so the
# dashboard runs but the game server cannot start outside the container.
DEV_DIR  := .dev
DEV_ADDR ?= 127.0.0.1:8080
DEV_ENV  := PANEL_ADDR=$(DEV_ADDR) \
	PANEL_GAME_AUTOSTART=false \
	SERVER_DIR=$(CURDIR)/$(DEV_DIR)/server \
	MODS_DIR=$(CURDIR)/mods \
	CONFIG_DIR=$(CURDIR)/config \
	STATS_DB_PATH=$(CURDIR)/$(DEV_DIR)/data/rankings.db

GO_SOURCES  := $(shell find $(PANEL_DIR) -name '*.go' -not -path '*/node_modules/*') \
	$(PANEL_DIR)/go.mod $(PANEL_DIR)/go.sum
WEB_SOURCES := $(shell find $(FRONTEND_DIR)/src $(FRONTEND_DIR)/public -type f 2>/dev/null) \
	$(FRONTEND_DIR)/index.html $(FRONTEND_DIR)/vite.config.js
NODE_STAMP  := $(FRONTEND_DIR)/node_modules/.modules.yaml
WEB_STAMP   := $(WEB_DIST)/index.html

.DEFAULT_GOAL := help
.PHONY: help deps web build run dev test vet fmt check image up down logs clean

help: ## List targets
	@awk 'BEGIN{FS=":.*## "} /^[a-z-]+:.*## /{printf "  %-8s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

$(NODE_STAMP): $(FRONTEND_DIR)/package.json $(FRONTEND_DIR)/pnpm-lock.yaml
	cd $(FRONTEND_DIR) && pnpm install --frozen-lockfile
	@touch $@

deps: $(NODE_STAMP) ## Install frontend dependencies

$(WEB_STAMP): $(NODE_STAMP) $(WEB_SOURCES)
	cd $(FRONTEND_DIR) && pnpm build

web: $(WEB_STAMP) ## Build frontend into the Go embed dir

$(BIN): $(WEB_STAMP) $(GO_SOURCES)
	@mkdir -p $(BIN_DIR)
	cd $(PANEL_DIR) && CGO_ENABLED=0 go build -o $(CURDIR)/$(BIN) $(CMD_PKG)

build: $(BIN) ## Build bin/l4d2-panel (same flags as the Docker build)

run: $(BIN) ## Run the built panel locally on DEV_ADDR
	@mkdir -p $(DEV_DIR)/server/left4dead2 $(DEV_DIR)/data
	$(DEV_ENV) ./$(BIN)

dev: $(BIN) ## Run the panel plus Vite dev server (hot reload on :5173)
	@mkdir -p $(DEV_DIR)/server/left4dead2 $(DEV_DIR)/data
	@trap 'kill 0' INT TERM EXIT; \
	$(DEV_ENV) ./$(BIN) & \
	cd $(FRONTEND_DIR) && pnpm dev

test: $(WEB_STAMP) ## Run Go tests (RUN=TestName to filter)
	cd $(PANEL_DIR) && go test ./... $(if $(RUN),-run '$(RUN)')

vet: $(WEB_STAMP) ## Run go vet
	cd $(PANEL_DIR) && go vet ./...

fmt: ## Format Go sources
	cd $(PANEL_DIR) && gofmt -w cmd internal

check: vet test ## vet + test

image: ## Build the Docker image
	docker compose build

up: ## Build and start the container
	docker compose up -d --build

down: ## Stop the container (keeps volumes)
	docker compose down

logs: ## Follow panel logs
	docker compose logs -f $(SERVICE)

clean: ## Remove build outputs and local dev state
	rm -rf $(BIN_DIR) $(WEB_DIST) $(DEV_DIR)
