.PHONY: check test test-race test-integration test-bench lint tidy

# The tests live in ./test next to each package, so they compile as external test
# packages and reach internals through the export_bridge.go files. Those files are
# behind the testbridge tag, which is why every command that compiles a test needs
# it -- and why the production build below deliberately does not.
BRIDGE_TAG := testbridge

check:				## Compile + static analysis
					go build ./...
					go vet -tags $(BRIDGE_TAG) ./...

test:				## run unit test
					go test -tags $(BRIDGE_TAG) ./...

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
RACE_ENV := CGO_LDFLAGS=-Wl,-w
endif
test-race:			## run unit test with the race detector
					$(RACE_ENV) go test -tags $(BRIDGE_TAG) -race -timeout 5m ./...

INTEGRATION_PKGS := $(shell grep -rl '^//go:build integration' --include='*_test.go' . \
                    | xargs -n1 dirname | sort -u | sed 's|^\./||; s|^|./|')
test-integration:	## run integration test against throwaway containers
					go test -tags integration,$(BRIDGE_TAG) -count=1 -timeout 10m -v $(INTEGRATION_PKGS)

test-bench:			## measure publish round-trip against a throwaway broker
					go test -tags integration,$(BRIDGE_TAG) -run '^$$' -bench 'BenchmarkPublish' -benchtime 200x ./internal/messaging/test

lint:				## golangci-lint over everything
					golangci-lint config verify
					golangci-lint run ./...

tidy:				## clean go mod
					go mod tidy
