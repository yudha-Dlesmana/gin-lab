.PHONY: dev docs docs-check

docs:			## Regenerate OpenAPI spec into ./docs
				swag init -d ./cmd/server,./internal/example -g main.go -o ./docs --parseInternal

docs-check:		## Fail if docs/ is stale or hand edited
				$(MAKE) docs
				git diff --exit-code docs/
				test -z "$$(git status --porcelain docs/)"

dev:			## Run server with hot reload
				air
