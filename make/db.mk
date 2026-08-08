.PHONY: migrate-create migrate-up migrate-down migrate-version

migrate-create:		## create fair migration: make migrate-create name=create_xxx_table
					migrate create -ext sql -dir migrations -seq $(name)

migrate-up:			## apply all migration: make migrate-up DB_URL="postgres://user:pass@host:port/dbname?sslmode=disable"
					@migrate -path migrations -database "$(DB_URL)" up

migrate-down:		## rollback 1 last migration: make migrate-down DB_URL="postgres://user:pass@host:port/dbname?sslmode=disable"
					@migrate -path migrations -database "$(DB_URL)" down 1

migrate-version:	## schema version: make migrate-version DB_URL="postgres://user:pass@host:port/dbname?sslmode=disable"
					@migrate -path migrations -database "$(DB_URL)" version
