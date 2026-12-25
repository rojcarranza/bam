VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/rojcarranza/bam/internal/cli.version=$(VERSION)

.PHONY: build install test lint check quick unit nightly e2e record check-fixtures check-names check-mods check-size docs stub release demos demos-seed demo check-demos

build:
	go build -ldflags "$(LDFLAGS)" -o bin/bam ./cmd/bam

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/bam

test:
	go test ./...

lint:
	golangci-lint run

# Every lint step and the size limit; .githooks/pre-push runs it on the commits being pushed.
check: export GOTOOLCHAIN = local
check:
	golangci-lint run
	gofmt -l . | (! grep .)
	shellcheck -f gcc scripts/*.sh docs/demos/*.sh docs/models/*.sh
	$(MAKE) check-fixtures
	$(MAKE) check-names
	git diff --quiet origin/main -- $(MOD) || $(MAKE) check-mods
	$(MAKE) check-demos
	$(MAKE) docs
	git status --porcelain docs/cli | (! grep .)
	CGO_ENABLED=0 GOOS=linux go vet ./...
	CGO_ENABLED=0 GOOS=linux go test -run '^$$' -exec true ./...
	$(MAKE) check-size

# Format, lint and build only, for use while working.
quick:
	gofmt -l . | (! grep .)
	golangci-lint run
	go build ./...

# Unit tests only: the e2e suite sits behind its build tag. -timeout bounds each package's run.
unit:
	go test -timeout 60s ./...

# The full suite guarding main, run nightly.
nightly:
	go test -race ./...
	go run ./tools/checksize
	go run ./tools/checkdemos
	$(MAKE) check-mods

# The lab scenario takes about nine minutes: -v shows each step as it happens,
# and go test would stop it at ten.
e2e:
	go test -tags e2e -v -timeout 60m ./e2e/... -args $(ARGS)

record:
	go run ./tools/record $(ARGS)

check-fixtures:
	go test ./internal/provider/bamboo -run TestFixtureGuard

# No name from the private list (SETUP.md) in what this branch adds to origin/main.
check-names:
	go run ./tools/checknames

# The Claude Code mod's own checks. Its hook API may change between Claude Code releases, so check
# runs them only for a branch that changes the mod, and an update never holds up another push.
# Building bam needs no Claude Code, so without it they are skipped.
MOD := .claude/skills/placeholder-guard
check-mods:
	@if command -v claude >/dev/null; then \
		claude plugin validate $(MOD) && claude plugin test $(MOD); \
	else \
		echo "check-mods: skipped, claude is not installed"; \
	fi

check-size:
	go run ./tools/checksize

docs:
	go run ./tools/gendocs

stub:
	go run ./tools/bamboostub $(ARGS)

release:
	./scripts/release.sh $(VERSION)

# README demo GIFs: recorded in a container against the lab Bamboo (docs/demos/README.md).
demos-seed:
	docs/demos/run.sh /demo/docs/demos/seed.sh

demos: demos-seed
	docs/demos/run.sh /demo/docs/demos/record.sh

demo:
	docs/demos/run.sh /demo/docs/demos/record.sh $(NAME)

check-demos:
	go run ./tools/checkdemos
