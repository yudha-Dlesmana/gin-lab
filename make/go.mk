.PHONY: check test test-race lint tidy

check:		## Compile + static analysis
			go build ./...
			go vet ./...

test:		## run unit test
			go test ./...

test-race:	## run unit test with the race detector
			go test -race -timeout 5m ./...

lint:		## golangci-lint over everything
			golangci-lint run ./...

tidy:		## clean go mod
			go mod tidy
