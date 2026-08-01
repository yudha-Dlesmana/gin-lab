-include .env

BINARY	:= server
CMD 	:= ./cmd/server
DB_URL	:= postgres://$(POSTGRES_USER):$(POSTGRES_PASSWORD)@$(POSTGRES_HOST):$(POSTGRES_PORT)/$(POSTGRES_NAME)?sslmode=$(POSTGRES_SSL_MODE)

.DEFAULT_GOAL := help

include make/*.mk


help:	## Show available targets
		@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
			| awk 'BEGIN {FS = ":.*?## "}; {printf "	\033[36m%-16s\033[0m %s\n", $$1, $$2}'

