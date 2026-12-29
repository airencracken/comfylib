# comfylib is a library: these targets only check it.
GOCYCLO ?= go run github.com/fzipp/gocyclo/cmd/gocyclo@v0.6.0
GOLANGCI_LINT ?= golangci-lint
FUZZTIME ?= 10s
# Mutations run one go test per entry, each in its own copy of the tree.
MUTATION_JOBS ?= $(shell nproc 2>/dev/null || echo 4)

# A go.work left in a worktree must never change what is tested.
export GOWORK := off

.DEFAULT_GOAL := help
.PHONY: help check fmt vet cyclo lint test test-race test-sandbox test-proxies test-mutation-anchors test-mutations test-engine test-ui fuzz-smoke

help: ## Show available commands
	@awk 'BEGIN {FS = ":.*## "} /^[a-zA-Z0-9_-]+:.*## / {printf "  %-16s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

# The checks are independent, so check runs them CHECK_JOBS at a time and
# prints each one's output whole when it finishes. CHECK_JOBS=1 runs them in turn.
CHECK_JOBS ?= 4
CHECK_STEPS := test-mutation-anchors test-suite test-oidc fmt vet cyclo lint test-race test-engine test-ui test-config test-mutations

check: ## Run every check that needs no extra services
	@$(MAKE) --no-print-directory -j$(CHECK_JOBS) --output-sync=target $(CHECK_STEPS)
	@echo 'All checks passed.'

fmt: ## Fail if any Go file needs gofmt
	@unformatted=$$(gofmt -l .) || exit 1; \
		if [ -n "$$unformatted" ]; then echo "Run gofmt on: $$unformatted"; exit 1; fi

vet: ## Run go vet, including the proxy integration test
	go vet ./...
	go vet -tags=proxyintegration ./...

cyclo: ## Fail on functions with cyclomatic complexity over 15
	$(GOCYCLO) -over 15 -ignore '_test\.go$$' .

lint: ## Run golangci-lint
	$(GOLANGCI_LINT) run --build-tags=proxyintegration ./...

test: ## Run Go tests
	go test -count=1 ./...

test-race: ## Run Go tests with the race detector
	go test -race -count=1 ./...

test-sandbox: ## Run tests that need a working bwrap
	COMFYWARE_SANDBOX_TEST=1 go test -race -count=1 ./...

test-proxies: ## Test generated nginx and Apache configurations in real servers
	go test -tags=proxyintegration -count=1 -timeout=60s ./proxyconfig/proxytest

test-mutation-anchors: ## Check every mutation entry still fits the tree, without running tests
	python3 tools/mutate.py --check mutations/*.json

test-mutations: ## Check that regression tests reject every mutation in mutations/
	python3 tools/mutate.py --jobs $(MUTATION_JOBS) mutations/*.json

test-engine: ## Self-test the mutation engine
	python3 tools/test_mutate.py
	python3 tools/test_race.py

fuzz-smoke: ## Run every fuzz target for FUZZTIME (default 10s)
	sh tools/fuzz.sh "$(FUZZTIME)"

test-ui: ## Check shared browser assertions and their mutations (requires node)
	node tools/test_ui_mutations.mjs

.PHONY: test-config
test-config: ## Check the shared service configuration convention
	python3 tools/check_service_config.py

.PHONY: test-suite
test-suite: ## Check shared controls and release-independent suite tooling
	node --test tools/test_suite.cjs tools/test_timezone.cjs tools/test_passkey.cjs
	python3 tools/test_suite_tools.py
	python3 tools/test_app_tools.py
	python3 tools/test_release_tools.py
	python3 tools/test_check_docs.py
	python3 tools/test_fuzz.py
	node --test --test-reporter=tap ui/uitest/runtime.test.mjs ui/uitest/suite.test.mjs ui/uitest/theme.test.mjs ui/uitest/metrics.test.mjs

.PHONY: test-oidc
test-oidc: ## Check the separately versioned optional OIDC module and identity mutations
	cd oidc && go vet ./... && go test -race -count=1 ./...
	python3 tools/test_oidc_mutations.py
