.PHONY: migrate-create migrate-up migrate-down migrate-version

migrate-create:		## create fair migration: make migrate-create name=create_xxx_table 
					migrate create -ext sql -dir migrations -seq $(name)

migrate-up:			## apply all migration
					@migrate -path migrations -database "$(DB_URL)" up

migrate-down:		## rollback 1 last migration
					@migrate -path migrations -database "$(DB_URL)" down 1

migrate-version:	## schema version 
					@migrate -path migrations -database "$(DB_URL)" version