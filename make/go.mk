.PHONY: check test test-race test-integration lint tidy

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

test-integration:	## run integration test against throwaway containers
					go test -tags integration -count=1 -timeout 10m ./internal/app/

lint:				## golangci-lint over everything
					golangci-lint config verify
					golangci-lint run ./...

tidy:				## clean go mod
					go mod tidy
