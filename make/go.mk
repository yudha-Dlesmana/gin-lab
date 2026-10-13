.PHONY: check test test-race test-integration test-bench test-layout lint tidy deps-major


BRIDGE_TAG := testbridge

TEST_PKGS = $(shell go list ./... | grep '/test$$')

check:				## Compile + static analysis
					go build ./...
					go vet -tags $(BRIDGE_TAG) ./...
					$(MAKE) test-layout

test:				## run unit test
					go test -tags $(BRIDGE_TAG) $(TEST_PKGS)

UNAME_S := $(shell uname -s)
ifeq ($(UNAME_S),Darwin)
RACE_ENV := CGO_LDFLAGS=-Wl,-w
endif
test-race:			## run unit test with the race detector
					$(RACE_ENV) go test -tags $(BRIDGE_TAG) -race -timeout 5m $(TEST_PKGS)

INTEGRATION_PKGS := $(shell grep -rl '^//go:build integration' --include='*_test.go' . \
                    | xargs -n1 dirname | sort -u | sed 's|^\./||; s|^|./|')
test-integration:	## run integration test against throwaway containers
					go test -tags integration,$(BRIDGE_TAG) -count=1 -timeout 10m $(INTEGRATION_PKGS)

test-bench:			## measure publish round-trip against a throwaway broker
					go test -tags integration,$(BRIDGE_TAG) -run '^$$' -bench 'BenchmarkPublish' -benchtime 200x ./internal/messaging/test

test-layout:		## fail if a test file sits outside its package's ./test folder
					@stray=$$(find . -name '*_test.go' -not -path './.git/*' | grep -v '/test/' || true); \
					if [ -n "$$stray" ]; then \
						echo "test files outside ./test, where the bridge cannot be reached:"; \
						echo "$$stray" | sed 's|^|  |'; \
						exit 1; \
					fi

lint:				## golangci-lint over everything
					golangci-lint config verify
					golangci-lint run ./...

tidy:				## clean go mod
					go mod tidy

deps-major:			## List dependencies that have a newer major version
					@go run github.com/icholy/gomajor@v0.15.0 list -major $(GOMAJOR_FLAGS)
