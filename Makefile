GO_DIRS := $(wildcard cmd internal pkg)
GO_PKGS := $(patsubst %,./%/...,$(GO_DIRS))
# Per-package floors; scripts/check-coverage.sh fails a package below its line.
COVERAGE_FLOORS := quality/coverage.txt
COVERAGE_PKGS := $(shell awk '$$1 !~ /^#/ && NF { print $$1 }' $(COVERAGE_FLOORS))
# Packages whose covered statements must not move between two runs (coverage-stable).
COVERAGE_STABLE_PKGS := internal/sched
COVERAGE_EXISTING := $(sort $(patsubst %/,%,$(dir $(wildcard $(addsuffix /*.go,$(COVERAGE_PKGS))))))

.PHONY: ci fast ci-static ci-test ci-test-sched ci-test-rest ci-test-shuffle-sched ci-test-shuffle-rest test-sched test-rest test-shuffle-rest test-shuffle-sched test-shuffle-owner test-shuffle-fanin test-shuffle-store test-shuffle-api ci-coverage ci-lint ci-checks check-source-rules check-ratchet build vet test test-shuffle test-crash check-test-shards coverage coverage-stable integration fmt-check shell-check script-test union-lists-check merge-markers-check check-no-sleeps check-go-statements check-docker-user check-test-first \
	check-file-size docs-check skills-check claude-shared-check private-check private-check-history scenario-check vendor-check lint vuln schema-check workflow-lint api-breaking gen gen-check \
	ui-unit ci-ui

# The local CI mirror: green before every push.
# The fast stage: lint first, so a push fails in seconds, not after the full mirror.
fast: fmt-check vet lint

# The CI jobs, one signal each; `ci` is their union, lint first.
ci-lint: fast
ci-test: build test test-shuffle test-crash
# The CI test jobs, each well under its limit; their union is ci-test (the `test` job gates on all of them).
ci-test-sched: test-sched
ci-test-rest: build test-rest
ci-test-shuffle-sched: test-shuffle-sched test-crash
ci-test-shuffle-rest: test-shuffle-rest test-shuffle-owner test-shuffle-fanin test-shuffle-store test-shuffle-api
ci-coverage: coverage
ci-checks: check-source-rules shell-check workflow-lint script-test union-lists-check merge-markers-check ui-unit check-no-sleeps check-go-statements check-docker-user check-test-first check-test-shards check-file-size docs-check skills-check claude-shared-check vendor-check \
	check-ratchet vuln schema-check private-check private-check-history scenario-check api-breaking gen-check
ci: fast ci-checks ci-test ci-coverage

check-source-rules:
	scripts/check-source-rules.sh

vendor-check:
	go mod tidy
	go mod vendor
	git diff --exit-code -- go.mod go.sum vendor
	@if [ -n "$$(git ls-files --others --exclude-standard -- vendor)" ]; then echo "vendor/ has untracked files: git add vendor"; exit 1; fi

lint:
	golangci-lint config verify
	golangci-lint run

vuln:
	govulncheck $(GO_PKGS)

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short=12 HEAD 2>/dev/null || echo unknown)

build:
	go build -ldflags "-X github.com/polandy/fanin/internal/version.Version=$(VERSION) -X github.com/polandy/fanin/internal/version.Commit=$(COMMIT)" -o bin/ ./cmd/...

vet:
	go vet $(GO_PKGS)

# checkptr off for modernc.org, race off for its SQLite and allocator only; see docs/dev/guidelines.md "Race-run speed".
RACE_GCFLAGS = -gcflags='modernc.org/...=-d=checkptr=0' \
	-gcflags='modernc.org/sqlite/lib=-d=checkptr=0 -race=false' -gcflags='modernc.org/memory=-d=checkptr=0 -race=false'
# The shuffle run's per-package timeout in seconds; check-test-time.sh warns past TEST_TIME_WARN percent of it.
SHUFFLE_TIMEOUT ?= 120
TEST_TIME_WARN ?= 75
# Coverage packages profiled in COVERAGE_SHARDS separate `go test -run` invocations, each under its own timeout.
COVERAGE_SHARDED := $(filter internal/sched,$(COVERAGE_EXISTING))
COVERAGE_UNSHARDED := $(filter-out $(COVERAGE_SHARDED),$(COVERAGE_EXISTING))
COVERAGE_SHARDS ?= 4
# Per-package timeouts in seconds of the coverage and integration runs, warned the same way.
COVERAGE_TIMEOUT ?= 300
INTEGRATION_TIMEOUT ?= 120

test: test-sched test-rest

# The plain race run, split so the CI jobs run side by side: internal/sched alone, then every other package.
# RUN=<regex> on the command line runs those tests only, without -race.
test-sched:
ifeq ($(origin RUN),command line)
	go test -count=1 -run '$(RUN)' ./internal/sched
else
	go test -race -count=1 $(RACE_GCFLAGS) ./internal/sched
endif

test-rest:
	go test -race -count=1 $(RACE_GCFLAGS) $$(go list $(GO_PKGS) | grep -vxF "$$(go list ./internal/sched)")

# The shuffle run shards the packages in SHARDED_PKGS by test name, each shard under its own SHUFFLE_TIMEOUT.
SHARDED_PKGS := ./internal/sched ./internal/owner ./cmd/fanin ./internal/store ./internal/api
SHUFFLE_SHARDS ?= 8
SHUFFLE_PKGS = $(shell go list $(GO_PKGS) | grep -vxF "$$(go list $(SHARDED_PKGS))")

# Shards of one package run side by side: three on a four-core CI runner, one on a host shared with other workers.
SHARD_JOBS ?= $(if $(CI),3,1)
# bash for the here-string: `exec` then leaves run-parallel.sh as make's own child, which gets make's signals.
test-shuffle-sched test-shuffle-owner test-shuffle-fanin test-shuffle-store test-shuffle-api test-crash: SHELL := bash

# The shuffle run in parts the CI jobs run side by side: the unsharded packages, then each sharded package.
test-shuffle: test-shuffle-rest test-shuffle-sched test-shuffle-owner test-shuffle-fanin test-shuffle-store test-shuffle-api

test-shuffle-rest:
	scripts/check-test-time.sh $(SHUFFLE_TIMEOUT) $(TEST_TIME_WARN) go test -race -count=1 $(RACE_GCFLAGS) -shuffle=on -timeout=$(SHUFFLE_TIMEOUT)s $(SHUFFLE_PKGS)

# A sched shard fills the cores itself; side by side its neighbors' CPU counts against its SHUFFLE_TIMEOUT.
test-shuffle-sched: SHARD_JOBS = 1
test-shuffle-sched:
	$(call shuffle-shards,./internal/sched)

test-shuffle-owner:
	$(call shuffle-shards,./internal/owner)

test-shuffle-fanin:
	$(call shuffle-shards,./cmd/fanin)

test-shuffle-store:
	$(call shuffle-shards,./internal/store)

test-shuffle-api:
	$(call shuffle-shards,./internal/api)

# One compile up front, then every shard of the package, SHARD_JOBS at once; a red shard does not stop the others.
define shuffle-shards
@go test -race -count=1 $(RACE_GCFLAGS) -run '^$$' $(1)
@cmds=$$(for i in $$(seq 0 $$(($(SHUFFLE_SHARDS) - 1))); do \
    regex=$$(scripts/test-shards.sh regex $(1) $(SHUFFLE_SHARDS) $$i) || exit 1; \
    printf '%s\t%s\n' "shard $$((i + 1))/$(SHUFFLE_SHARDS) of $(1)" \
      "scripts/check-test-time.sh $(SHUFFLE_TIMEOUT) $(TEST_TIME_WARN) go test -race -count=1 $(RACE_GCFLAGS) -shuffle=on -timeout=$(SHUFFLE_TIMEOUT)s -run '$$regex' $(1)"; \
  done) && exec scripts/run-parallel.sh $(SHARD_JOBS) <<< "$$cmds"
endef

# RP-12 at full size: TestCrashOrder replays every write index without -race or cover, part k of CRASH_PARTS per go test.
CRASH_PARTS ?= 4
# One part fills all cores by itself: three at once took 114s each instead of 38 to 48s and saved nothing.
CRASH_JOBS ?= 1
test-crash:
	@go test -count=1 -run '^$$' ./internal/sched
	@cmds=$$(for k in $$(seq 0 $$(($(CRASH_PARTS) - 1))); do \
	    printf '%s\t%s\n' "crash replay part $$((k + 1))/$(CRASH_PARTS)" \
	      "scripts/check-test-time.sh $(SHUFFLE_TIMEOUT) $(TEST_TIME_WARN) go test -count=1 -timeout=$(SHUFFLE_TIMEOUT)s -run '^TestCrashOrder$$' ./internal/sched -sched.part=$$k/$(CRASH_PARTS)"; \
	  done) && exec scripts/run-parallel.sh $(CRASH_JOBS) <<< "$$cmds"

# Every test of each sharded package runs in exactly one shard.
check-test-shards:
	@for pkg in $(SHARDED_PKGS); do scripts/test-shards.sh check $$pkg $(SHUFFLE_SHARDS) || exit 1; done

# Each cover-sharded.sh run is its own recipe line: a direct child of make, so make's signals reach it.
define cover-package
@scripts/cover-sharded.sh $(COVERAGE_TIMEOUT) $(TEST_TIME_WARN) $(COVERAGE_SHARDS) $(SHARD_JOBS) cover-$(notdir $(1)).out $(1)

endef
define cover-stable-package
@scripts/cover-sharded.sh $(COVERAGE_TIMEOUT) $(TEST_TIME_WARN) $(COVERAGE_SHARDS) $(SHARD_JOBS) cover-stable-$(notdir $(1)).out $(1) -shuffle=on
@scripts/check-coverage-stable.sh cover.out cover-stable-$(notdir $(1)).out $(1)

endef

# Profiles only the gated packages: cover mode fails on packages without tests (no covdata tool).
coverage:
ifeq ($(COVERAGE_EXISTING),)
	@echo "coverage: no gated package exists yet, skipped"
else
	@scripts/check-test-time.sh $(COVERAGE_TIMEOUT) $(TEST_TIME_WARN) go test -count=1 -timeout=$(COVERAGE_TIMEOUT)s -coverprofile=cover.out $(patsubst %,./%/...,$(COVERAGE_UNSHARDED))
	$(foreach p,$(COVERAGE_SHARDED),$(call cover-package,$(p)))
	@scripts/merge-coverage.sh cover.out cover.out $(foreach p,$(COVERAGE_SHARDED),cover-$(notdir $(p)).out)
	@scripts/check-coverage.sh cover.out $(COVERAGE_FLOORS)
	@$(MAKE) --no-print-directory coverage-stable
endif

# Profiles each package of COVERAGE_STABLE_PKGS once more, shuffled, and fails when it covers other statements than cover.out.
coverage-stable:
	$(foreach p,$(COVERAGE_STABLE_PKGS),$(call cover-stable-package,$(p)))

# Real-process tests against fake herdr, gh, claude and git on PATH, in the packages that have them.
INTEGRATION_PKGS = $(sort $(patsubst %/,./%,$(dir $(shell grep -rl --include='*_test.go' '^//go:build integration' $(GO_DIRS)))))
integration:
	scripts/check-test-time.sh $(INTEGRATION_TIMEOUT) $(TEST_TIME_WARN) go test -count=1 -p 1 -tags integration -timeout=$(INTEGRATION_TIMEOUT)s $(INTEGRATION_PKGS)

fmt-check:
	@out="$$(gofmt -l $(GO_DIRS))"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

shell-check:
	bash -n scripts/*.sh internal/mergecheck/check.sh
	shellcheck scripts/*.sh internal/mergecheck/check.sh

check-test-first:
	scripts/check-test-first.sh

script-test:
	scripts/test-checks.sh

# No merge=union list file (.gitattributes) holds a duplicated entry.
union-lists-check:
	scripts/check-union-lists.sh

# No tracked file outside vendor/ holds a conflict marker (a merge committed with its markers).
merge-markers-check:
	bash internal/mergecheck/check.sh markers

check-no-sleeps:
	scripts/check-no-sleeps.sh $(GO_DIRS)

check-go-statements:
	scripts/check-go-statements.sh $(GO_DIRS)

check-docker-user:
	scripts/check-docker-user.sh

check-file-size:
	scripts/check-file-size.sh 400 scripts/file-size-exceptions.txt $(GO_DIRS)

# No quality number gets worse; a better one lowers quality/baseline.json in the same PR.
check-ratchet:
	scripts/check-ratchet.sh quality/baseline.json

docs-check:
	scripts/check-docs-links.sh

skills-check:
	scripts/check-skills.sh

# The committed skills and settings equal source plus overlay (docs/dev/claude-shared.md).
claude-shared-check:
	scripts/claude-shared.sh check shared/claude .claude/overlay .claude

private-check:
	scripts/check-private-data.sh

private-check-history:
	scripts/check-private-data.sh --history

# The generated Go client and models (oapi-codegen, vendored) follow docs/dev/openapi.yaml.
gen:
	go generate ./internal/api/gen

gen-check:
	scripts/check-gen.sh

# Every example config tree validates.
schema-check:
	go run ./internal/config/cmd/schemacheck config/examples

# Every scenario has a test, an exception (scripts/scenario-exceptions.txt) or an open mark (scripts/scenario-open.txt).
scenario-check:
	go run ./cmd/scenariocheck -strict

# The OpenAPI file never breaks the API against origin/main (oasdiff, pinned in the flake).
api-breaking:
	scripts/check-api-breaking.sh "" docs/dev/openapi.yaml

# Workflow lint: syntax and shell (actionlint), security and unpinned actions (zizmor, offline).
workflow-lint:
	actionlint
	zizmor --offline --min-severity medium .github

# Pure Node tests of the web UI (no browser, no dependencies): the pipeline layout and the render matrix.
ui-unit:
	cd scripts/render && npm test

# The browser tests and the render shots through the pinned Playwright container (docker); required for a PR that
# touches internal/api/web, run by the `render` CI job.
ci-ui:
	scripts/ci-ui.sh render

# Refresh the web UI's icons from docs/brand/icon (the single source); TestUIR14d_IconsAreTheBrandFiles checks equality.
.PHONY: sync-icons
sync-icons:
	cp docs/brand/icon/favicon.svg docs/brand/icon/favicon.ico docs/brand/icon/apple-touch-icon.png internal/api/web/
	cp docs/brand/icon/fanin-icon-192.png internal/api/web/icon-192.png
	cp docs/brand/icon/fanin-icon-512.png internal/api/web/icon-512.png
