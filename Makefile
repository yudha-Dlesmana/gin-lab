BINARY	:= server
CMD 	:= ./cmd/server

.PHONY: help dev docs check test tidy

help:	## Show available targets
		@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
			| awk 'BEGIN {FS = ":.*?## "}; {printf "	\033[36m%-8s\033[0m %s\n", $$1, $$2}'

docs:	## Regenerate OpenAPI spec into ./docs
		swag init -d ./cmd/server,./internal/health -g main.go -o ./docs --parseInternal

dev:	## Run server with hot reload
		air

check:	## Compile + static analysis
		go build ./...
		go vet ./...
	
test:
		go test ./...

tidy:
		go mod tidy