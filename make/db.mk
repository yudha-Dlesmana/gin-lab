DB_URL	:= pgx5://$(POSTGRES_USER):$(POSTGRES_PASSWORD)@$(POSTGRES_HOST):$(POSTGRES_PORT)/$(POSTGRES_NAME)?sslmode=$(POSTGRES_SSL_MODE)

.PHONY: migrate-create migrate-up migrate-down migrate-fix migrate-version

migrate-create:		## create a new migration: make migrate-create name=migration_target_snakecase
					migrate create -ext sql -dir migrations -seq $(name)

migrate-up:			## apply all migration
					@migrate -path migrations -database "$(DB_URL)" up

migrate-down:		## rollback 1 last migration
					@migrate -path migrations -database "$(DB_URL)" down 1

migrate-fix:		## force schema version back to the last clean one
					@V=$$(migrate -path migrations -database "$(DB_URL)" version 2>&1) ; \
					if [ $$? -ne 0 ]; then echo "no version recorded, nothing to fix"; exit 0; fi ; \
					V=$$(echo "$$V" | awk '{print $$1}') ; \
					if [ "$$V" = "1" ]; then T=-1; else T=$$((V - 1)); fi ; \
					echo "force $$V -> $$T" ; \
					migrate -path migrations -database "$(DB_URL)" force -- $$T

migrate-version:	## schema version
					@migrate -path migrations -database "$(DB_URL)" version
