.PHONY: dev docs docs-check

docs:			## Regenerate OpenAPI spec into ./docs
				swag init -d ./cmd/server -g main.go -o ./docs --parseInternal

docs-check:		## Fail if docs/ is stale or hand edited
				$(MAKE) docs
				git diff --exit-code docs/
				test -z "$$(git status --porcelain docs/)"

dev:			## Run server with hot reload
				air
# scaffold:drop-begin

.PHONY: scaffold test-scaffold

scaffold:		## New service from this boilerplate
				@test -n "$(name)" -a -n "$(out)" || { echo "usage: make scaffold name=<svc> out=<dir> [module=<path>]"; exit 2; }
				go run -C tools/scaffold . -src "$(CURDIR)" -name "$(name)" -out "$(abspath $(patsubst ~%,$(HOME)%,$(out)))" $(if $(module),-module "$(module)")

test-scaffold:	## Scaffold into a temp dir, then build and test the result
				go test -C tools/scaffold -tags scaffold -count=1 ./test
# scaffold:drop-end
