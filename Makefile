GIT ?= git
GO ?= go
GOFMT ?= gofmt

TOPDIR := $(realpath $(dir $(lastword $(MAKEFILE_LIST))))

GIT_HASH = $(shell $(GIT) rev-parse --revs-only --short HEAD 2>/dev/null)
BUILD_ARGS = -ldflags "-X github.com/veraison/corim-store/pkg/build.Build=$(GIT_HASH)"

export TEST_DB_FILE

.PHONY: build
build:
	$(GO) build $(BUILD_ARGS) github.com/veraison/corim-store/cmd/corim-store

.PHONY: test
test:
	$(GO) test -p 1 -tags=test ./... $(TEST_ARGS)

.PHONY: test-dbms
test-dbms:
	@if ! scripts/db-container.sh check-image; then \
		echo "building DB container..."; \
		scripts/db-container.sh build >/dev/null; \
	fi
	@scripts/db-container.sh start
	@echo "PostgreSQL:"
	@TEST_DBMS=postgres $(MAKE) -s test
	@echo "MariaDB:"
	@TEST_DBMS=mariadb $(MAKE) -s test
	@scripts/db-container.sh stop

.PHONY: integ-test
integ-test:
	@scripts/integration-tests.sh setup
	@scripts/integration-tests.sh run
	@scripts/integration-tests.sh teardown

.PHONY: fmt format gofmt
fmt format gofmt: */*/*.go */*/*/*.go
	$(GOFMT) -w */*/*.go */*/*/*.go

# the default (.) only lints the root package
GOMODS := ./...
include mk/lint.mk

GOTEST_COVER_ARGS := -tags=test

include mk/cover.mk

.PHONY: cover-report coverage-report report
cover-report coverage-report report: coverage
	$(GO) tool cover -html=$(TOPDIR)/cover.out

.PHONY: presubmit
presubmit:
	@$(MAKE) -s format && $(MAKE) -s test && $(MAKE) -s lint && $(MAKE) -s coverage
	@if ! $(GIT) diff-index --quiet HEAD --; then \
		echo -e "\033[1;31mUNCOMMITED CHANGES!\033[0m"; \
		exit 2; \
	 fi

define HELP_TEXT
Usage: make [target]

Targets:
    build:
        Build the project.
    test:
	Run unit tests. Set TEST_DB_FILE to specify the path for the sqlite DB
	file to be used for tests (by default in-memory DB is used).
	Placeholder sequence @test@ inside TEST_DB_FILE will be replace by the
	name of the test. Alternatively, TEST_DBMS variable may be set to either
	"postgres" or "mariadb" to run the tests against corresponding database
	server. The Docker container with the database servers must first be
	manually stated via scripts/db-container.sh script (run the script with
	-h flag to see its help output for details).
    test-dbms:
	Run unit tests (as with "test" target above) against PostgreSQL and
	MariaDB. A Docker container with these servers is automatically started
	prior to running the tests, and shut down after test execution.
    integ-test:
        Run integration tests. These rely on a Docker container running database
        servers.
    lint:
        Run golangci-lint.
    fmt, format, gofmt:
        Run gofmt -w on Go sourcefiles, fixing any formatting issues.
    cover, coverage:
        Report test coverage and generate cover.out. Thresholds and excluded
        paths are set in .testcoverage.yml.
    cover-report, coverage-report, report:
        Open a detailed HTML coverage report in default browser.
    presubmit:
        This target should be run before creating a pull request. It is a
        combination of test, lint, format, and cover targets. Make sure you
        commit everything before running this.
        (Note: if you see UNCOMMITED CHANGES error when you don't expect it,
        that means "make fmt" resulted in formatting fixes, and you ought to
        fixup relevant commits.)
endef
export HELP_TEXT

.PHONY: help
help:
	@echo "$$HELP_TEXT"
