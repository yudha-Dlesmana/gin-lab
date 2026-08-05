.PHONY: dev docs

docs:	## Regenerate OpenAPI spec into ./docs
		swag init -d ./cmd/server,./internal/example -g main.go -o ./docs --parseInternal

dev:	## Run server with hot reload
		air