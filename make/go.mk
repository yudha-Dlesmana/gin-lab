.PHONY: check test test-race test-integration test-bench lint tidy

check:				## Compile + static analysis
					go build ./...
					go vet ./...

test:				## run unit test
					go test ./...

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
RACE_ENV := CGO_LDFLAGS=-Wl,-w
endif
test-race:			## run unit test with the race detector
					$(RACE_ENV) go test -race -timeout 5m ./...

INTEGRATION_PKGS := $(shell grep -rl '^//go:build integration' --include='*_test.go' . \
                    | xargs -n1 dirname | sort -u | sed 's|^\./||; s|^|./|')
test-integration:	## run integration test against throwaway containers
					go test -tags integration -count=1 -timeout 10m -v $(INTEGRATION_PKGS)

test-bench:			## measure publish round-trip against a throwaway broker
					go test -tags integration -run '^$$' -bench 'BenchmarkPublish' -benchtime 200x ./internal/messaging

lint:				## golangci-lint over everything
					golangci-lint config verify
					golangci-lint run ./...

tidy:				## clean go mod
					go mod tidy
