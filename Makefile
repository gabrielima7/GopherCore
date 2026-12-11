.PHONY: all lint nilaway test fuzz security vulncheck sbom audit tidy fmt vet install-tools help

export GOTOOLCHAIN ?= auto

# Pinned versions of development tools (bump here to upgrade)
GOLANGCI_LINT_VERSION := v2.16.0
NILAWAY_VERSION := v0.0.0-20261207123437-be94db5d41cc
GOSEC_VERSION := v2.30.0
GOVULNCHECK_VERSION := v1.10.0

# Default target
all: audit

## help: Show this help message
help:
	@echo "GopherCore — Makefile targets:"
	@echo ""
	@echo "  make lint        Run golangci-lint + NilAway"
	@echo "  make nilaway     Run NilAway static nil analysis"
	@echo "  make test        Run tests with coverage and race detector"
	@echo "  make fuzz        Run fuzz tests (30s per target)"
	@echo "  make security    Run gosec security analysis"
	@echo "  make vulncheck   Run govulncheck dependency audit"
	@echo "  make sbom        Generate SPDX SBOM via Syft"
	@echo "  make audit       Run all checks (lint + test + security + vulncheck + sbom)"
	@echo "  make tidy        Tidy go.mod and go.sum"
	@echo "  make fmt         Format all Go files"
	@echo "  make vet         Run go vet"
	@echo "  make install-tools  Install required development tools"
	@echo ""

## install-tools: Install golangci-lint, nilaway, gosec, govulncheck
install-tools:
	@echo "==> Installing development tools..."
	go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	go install go.uber.org/nilaway/cmd/nilaway@$(NILAWAY_VERSION)
	go install github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION)
	go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)
	@echo "==> Done."

## fmt: Format all Go source files
fmt:
	@echo "==> Formatting..."
	gofmt -s -w .

## vet: Run go vet
vet:
	@echo "==> Running go vet..."
	go vet ./...

## nilaway: Run NilAway static nil dereference analysis
nilaway:
	@echo "==> Running NilAway..."
	@go install go.uber.org/nilaway/cmd/nilaway@$(NILAWAY_VERSION)
	@GOBIN_PATH="$$(go env GOBIN)"; \
	if [ -z "$$GOBIN_PATH" ]; then \
		GOBIN_PATH="$$(go env GOPATH)/bin"; \
	fi; \
	"$$GOBIN_PATH/nilaway" ./...

## lint: Run golangci-lint + NilAway
lint:
	@echo "==> Running linters..."
	@go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
	@GOBIN_PATH="$$(go env GOBIN)"; \
	if [ -z "$$GOBIN_PATH" ]; then \
		GOBIN_PATH="$$(go env GOPATH)/bin"; \
	fi; \
	"$$GOBIN_PATH/golangci-lint" run ./...
	@$(MAKE) nilaway

## test: Run tests with coverage and race detector
test:
	@echo "==> Running tests..."
	go test -cover -race -count=1 -timeout=5m ./...

## fuzz: Run fuzz tests for 30s per package
fuzz:
	@echo "==> Running fuzz tests..."
	@for pkg in async config dbkit grpckit httpkit result retry circuitbreaker guard cachekit; do \
		echo "  -> Fuzzing $$pkg..."; \
		output=""; status=0; \
		for f in $$(go test -list=Fuzz ./$$pkg/ | grep "^Fuzz"); do \
			out=$$(go test -fuzz="^$${f}$$" -fuzztime=30s ./$$pkg/ 2>&1); \
			st=$$?; \
			output="$${output}$${out}\n"; \
			if [ $$st -ne 0 ]; then status=$$st; break; fi; \
		done; \
		output=$$(echo "$$output" | grep -v "testing: will not fuzz"); \
		if [ $$status -ne 0 ]; then \
			if echo "$$output" | grep -q "context deadline exceeded" && ! echo "$$output" | grep -i -q "failing input"; then \
				echo "$$output"; \
				echo "  -> Fuzzing $$pkg completed (deadline reached)"; \
			else \
				echo "$$output"; \
				exit 1; \
			fi; \
		else \
			echo "$$output"; \
		fi; \
	done

## security: Run gosec static security analysis
security:
	@echo "==> Running gosec..."
	@go install github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION)
	@GOBIN_PATH="$$(go env GOBIN)"; \
	if [ -z "$$GOBIN_PATH" ]; then \
		GOBIN_PATH="$$(go env GOPATH)/bin"; \
	fi; \
	"$$GOBIN_PATH/gosec" -quiet ./...

## vulncheck: Run govulncheck dependency vulnerability check
vulncheck:
	@echo "==> Running govulncheck..."
	@set -e; \
	VER="$$(go env GOVERSION)"; \
	case "$$VER" in \
		go1.26.11) export GOTOOLCHAIN=go1.26.12 ;; \
		go1.27.4)  export GOTOOLCHAIN=go1.27.5 ;; \
	esac; \
	go install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION); \
	GOBIN_PATH="$$(go env GOBIN)"; \
	if [ -z "$$GOBIN_PATH" ]; then \
		GOBIN_PATH="$$(go env GOPATH)/bin"; \
	fi; \
	"$$GOBIN_PATH/govulncheck" ./...

## tidy: Clean up go.mod and go.sum
tidy:
	@echo "==> Tidying modules..."
	go mod tidy

## sbom: Generate SBOM using syft
sbom:
	@echo "==> Generating SBOM..."
	@GOBIN_PATH="$$(go env GOBIN)"; \
	if [ -z "$$GOBIN_PATH" ]; then \
		GOBIN_PATH="$$(go env GOPATH)/bin"; \
	fi; \
	if ! command -v "$$GOBIN_PATH/syft" > /dev/null 2>&1 && ! command -v syft > /dev/null 2>&1; then \
		echo "    Syft not found. Installing into $$GOBIN_PATH..."; \
		curl -sSfL https://raw.githubusercontent.com/anchore/syft/main/install.sh | sh -s -- -b "$$GOBIN_PATH"; \
	fi; \
	SYFT_BIN="syft"; \
	if [ -x "$$GOBIN_PATH/syft" ]; then \
		SYFT_BIN="$$GOBIN_PATH/syft"; \
	fi; \
	CUR_VER=$$(git describe --tags --abbrev=0 2>/dev/null | sed 's/^v//' || echo "0.6.0"); \
	if [ -z "$$CUR_VER" ] || [ "$$CUR_VER" = "0.5.1" ]; then CUR_VER="0.6.0"; fi; \
	"$$SYFT_BIN" scan dir:. --source-name GopherCore --source-version "$$CUR_VER" -o spdx-json > gophercore-sbom.spdx.json

## audit: Run all checks (lint + test + security + vulncheck + sbom)
audit: lint vet test security vulncheck sbom
	@echo ""
	@echo "==> All checks passed!"
