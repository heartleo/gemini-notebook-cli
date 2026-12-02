# Makefile for gemini-notebook-cli.
#
# `make test` runs the unit tests and a round-trip smoke test of the built
# executable and says plainly whether it passed, `make cover` measures
# coverage, `make fuzz` runs the fuzzers, `make cross` proves the release
# targets still build, and `make clean` / `make distclean` remove what the
# other targets produced.
#
# Executables are built in the project root and are ignored by Git. The
# recipes use POSIX sh; on Windows run make from Git Bash or MSYS2.

GO_VERSION := 1.26.11

GO       ?= go
EXE      := $(shell $(GO) env GOEXE)
BIN      := gemini-notebook-cli$(EXE)
CMD      := ./cmd/gemini-notebook-cli
VERSION  ?= dev
SRC_DIRS := cmd internal notebook

# Go's race detector needs cgo; run `make test RACE=` where it is unavailable.
RACE     ?= -race
FUZZTIME ?= 10s

# Pinned tool versions, run with the toolchain selected for this module.
STATICCHECK   ?= honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK   ?= golang.org/x/vuln/cmd/govulncheck@v1.10.0
GOLANGCI_LINT ?= github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.11.3
# An installed gitleaks is used when there is one; otherwise the pinned version.
GITLEAKS      ?= $(or $(shell command -v gitleaks 2>/dev/null),$(GO) run github.com/zricethezav/gitleaks/v8@v8.30.0)

# The release targets built by .github/workflows/release.yml.
PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64

# Fuzz targets as package:function. Go runs one fuzz target per invocation.
FUZZ_TARGETS := ./notebook:FuzzNormalizeNotebook ./notebook:FuzzValidateSource ./internal/auth:FuzzParseRedirect

.DEFAULT_GOAL := all

.PHONY: all build test check unit smoke cover fuzz cross lint fmt fmtcheck tidy vet \
        staticcheck golangci vuln secrets secrets-staged hooks go-version clean distclean help

all: build

build:
	$(GO) build -trimpath -ldflags "-X main._version=$(VERSION)" -o $(BIN) $(CMD)

# The unit tests, then a round trip through the built executable.
test: unit smoke
	@echo '		*** gemini-notebook-cli test OK ***'

unit:
	$(GO) test $(RACE) -count=1 ./...

# Offline round-trip checks of the built executable: no credentials, no
# network, and the configuration file is a throwaway.
smoke: build
	@set -e; \
	tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; \
	export GEMINI_NOTEBOOK_CONFIG="$$tmp/config.json"; \
	fail() { echo '		*** gemini-notebook-cli smoke test FAILED: '"$$1"' ***'; exit 1; }; \
	./$(BIN) --version | grep -q 'version $(VERSION)' || fail "--version"; \
	plan=$$(./$(BIN) sources add NB --text hello --dry-run); \
	echo "$$plan" | grep -q '/v1/notebooks/NB/sources' || fail "text dry-run URL"; \
	echo "$$plan" | grep -q 'hello' || fail "text dry-run body"; \
	printf '# smoke\n' > "$$tmp/smoke.md"; \
	plan=$$(./$(BIN) sources upload NB "$$tmp/smoke.md" --dry-run); \
	echo "$$plan" | grep -q 'sources:upload' || fail "upload dry-run URL"; \
	echo "$$plan" | grep -q 'text/markdown' || fail "upload dry-run MIME type"; \
	plan=$$(GEMINI_NOTEBOOK_ACCESS_TOKEN=smoke-secret-token ./$(BIN) sources add NB --text hello --dry-run); \
	if echo "$$plan" | grep -q 'smoke-secret-token'; then fail "dry-run leaked a token"; fi; \
	rc=0; ./$(BIN) sources add NB --dry-run >/dev/null 2>&1 || rc=$$?; \
	test $$rc -eq 2 || fail "usage error exit code $$rc, want 2"; \
	rc=0; ./$(BIN) auth login --no-interactive >/dev/null 2>&1 || rc=$$?; \
	test $$rc -eq 2 || fail "non-interactive login exit code $$rc, want 2"; \
	echo '		*** gemini-notebook-cli smoke test OK ***'

cover:
	$(GO) test -count=1 -covermode=atomic -coverprofile=coverage.out ./...
	$(GO) tool cover -func=coverage.out | tail -n 1

# Each fuzz target runs for $(FUZZTIME); the seed corpora also run in `make unit`.
fuzz:
	@set -e; for t in $(FUZZ_TARGETS); do \
		pkg=$${t%%:*}; fn=$${t##*:}; \
		echo "fuzz $$fn for $(FUZZTIME)"; \
		$(GO) test -run '^$$' -fuzz "^$$fn\$$" -fuzztime $(FUZZTIME) $$pkg; \
	done

# Cross-compile every release target into the project root.
cross:
	@set -e; for p in $(PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; ext=; \
		if [ "$$os" = windows ]; then ext=.exe; fi; \
		echo "build $$os/$$arch"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -buildvcs=false \
			-ldflags "-s -w -X main._version=$(VERSION)" \
			-o gemini-notebook-cli-$$os-$$arch$$ext $(CMD); \
	done

# The gate to pass before delivery; .github/workflows/ci.yml runs the same checks.
check: go-version lint test secrets

lint: fmtcheck tidy vet staticcheck golangci

go-version:
	@v=$$($(GO) env GOVERSION); \
	if [ "$$v" != "go$(GO_VERSION)" ]; then \
		echo "need Go $(GO_VERSION), have $$v"; exit 1; \
	fi

fmt:
	gofmt -w $(SRC_DIRS)

fmtcheck:
	@out=$$(gofmt -l $(SRC_DIRS)); \
	if [ -n "$$out" ]; then echo "gofmt needed (run make fmt):"; echo "$$out"; exit 1; fi

tidy:
	$(GO) mod tidy -diff

vet:
	$(GO) vet ./...

staticcheck:
	$(GO) run $(STATICCHECK) ./...

golangci:
	$(GO) run $(GOLANGCI_LINT) run ./...

vuln:
	$(GO) run $(GOVULNCHECK) ./...

# Scan the commit history and the staged changes for credentials and personal
# identifiers with the rules in .gitleaks.toml.
secrets:
	$(GITLEAKS) git . --config .gitleaks.toml --no-banner --redact
	$(GITLEAKS) git . --config .gitleaks.toml --pre-commit --staged --no-banner --redact

# The same scan, limited to the staged changes; the pre-commit hook runs it.
secrets-staged:
	$(GITLEAKS) git . --config .gitleaks.toml --pre-commit --staged --no-banner --redact

# Run the pre-commit scan in this clone.
hooks:
	git config core.hooksPath .githooks

clean:
	rm -f $(BIN) gemini-notebook-cli-* coverage.out

distclean: clean
	rm -rf bin dist

help:
	@echo 'build      build $(BIN) in the project root'
	@echo 'test       unit tests plus the offline smoke test (default gate)'
	@echo 'check      go-version, lint, test, and secrets: run before delivery'
	@echo 'cover      coverage summary; coverage.out is the full profile'
	@echo 'fuzz       run each fuzz target for FUZZTIME (default $(FUZZTIME))'
	@echo 'cross      build the five release targets into the project root'
	@echo 'lint       gofmt, go mod tidy, go vet, staticcheck, golangci-lint'
	@echo 'vuln       govulncheck'
	@echo 'secrets    scan history and staged changes for credentials'
	@echo 'hooks      scan every commit for credentials in this clone'
	@echo 'clean      remove executables and coverage.out'
	@echo 'distclean  clean, plus bin/ and dist/'
