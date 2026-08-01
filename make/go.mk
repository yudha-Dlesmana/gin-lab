.PHONY: check test tidy

check:	## Compile + static analysis
		go build ./...
		go vet ./...
	
test:	## run unit test
		go test ./...

tidy:	## clean go mod
		go mod tidy