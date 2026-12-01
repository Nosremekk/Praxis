SHELL := /bin/bash

BINARY_NAME := praxis
BUILD_DIR   := bin
CMD_PKG     := ./cmd/praxis
VERSION_PKG := praxis/internal/version

VERSION    ?= 0.1.0-dev
COMMIT     := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
BUILD_TIME := $(shell date -u +"%Y-%m-%dT%H:%M:%SZ")

LDFLAGS := -X '$(VERSION_PKG).Version=$(VERSION)' \
           -X '$(VERSION_PKG).Commit=$(COMMIT)' \
           -X '$(VERSION_PKG).BuildTime=$(BUILD_TIME)'

.PHONY: all help fmt fmt-check vet test test-race build check clean

all: check

help: ## Exibe os alvos disponíveis no Makefile
	@grep -E '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

fmt: ## Formata todo o código Go com go fmt
	go fmt ./...

fmt-check: ## Verifica se há arquivos Go fora do padrão gofmt
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then \
		echo "Arquivos não formatados:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi

vet: ## Executa análise estática com go vet
	go vet ./...

test: ## Executa testes unitários sem cache
	go test -count=1 -v ./...

test-race: ## Executa testes unitários com detector de condições de corrida sem cache
	go test -race -count=1 ./...

build: ## Compila o binário em bin/praxis e valida go build ./cmd/praxis
	@mkdir -p $(BUILD_DIR)
	go build -ldflags "$(LDFLAGS)" -o $(BUILD_DIR)/$(BINARY_NAME) $(CMD_PKG)

check: fmt-check vet test test-race build ## Executa toda a suíte de validação obrigatória

clean: ## Remove artefatos de compilação locais
	rm -rf $(BUILD_DIR) $(BINARY_NAME)
