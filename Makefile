-include .env

BINARY	:= server
CMD 	:= ./cmd/server

.DEFAULT_GOAL := help

include make/ci.mk make/go.mk make/dev.mk make/db.mk make/docker.mk make/k8s.mk

help:	## Show available targets
		@grep -hE '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) \
			| awk 'BEGIN {FS = ":.*?## "}; {printf "	\033[36m%-16s\033[0m %s\n", $$1, $$2}'

