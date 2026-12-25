VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X github.com/rojcarranza/bam/internal/cli.version=$(VERSION)

.PHONY: build install test lint check quick unit nightly e2e record check-fixtures check-size docs stub release demos demos-seed demo check-demos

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

e2e:
	go test -tags e2e ./e2e/... -args $(ARGS)

record:
	go run ./tools/record $(ARGS)

check-fixtures:
	go test ./internal/provider/bamboo -run TestFixtureGuard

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
