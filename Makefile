# Always target the local Docker engine, whatever `docker context use` is set to globally.
export DOCKER_CONTEXT := default
export UID := $(shell id -u)
export GID := $(shell id -g)
DC := docker compose

.PHONY: up down build syld logs ps migrate test demo demo-remove lab-up lab-down admin

up:            ## start the whole stack (http://localhost:8088)
	$(DC) up -d --build
down:
	$(DC) down
build:
	$(DC) build
syld:          ## rebuild and restart the Go server after a change
	$(DC) up -d --build syld
logs:
	$(DC) logs -f --tail=100
ps:
	$(DC) ps
migrate:       ## syld does this as it starts; this runs only the schema step
	$(DC) exec syld syld migrate
test:          ## Go tests against the dev database (in a throwaway Go container on the stack's network)
	docker run --rm -v "$(CURDIR)/server:/src" -w /src --network syltech_default --env-file .env \
		-e PGHOST=postgres golang:1.27-alpine sh -c \
		'go test -count=1 -p 1 ./...'

demo:          ## demo providers + routers for trying the customer journey (dev only; sign-ins in .demo/accounts.json)
	$(DC) exec syld syld demo
demo-remove:
	$(DC) exec syld syld demo remove

lab-up:        ## start the virtual MikroTik routers (chr1..chr3)
	$(DC) --profile lab up -d chr1 chr2 chr3
lab-down:
	$(DC) --profile lab stop chr1 chr2 chr3

admin:         ## create the local platform super admin (admin@syltech.co.ke) with the password in DEV_PLATFORM_ADMIN_PASSWORD
	$(DC) exec -T -e SYLD_PASSWORD="$$(grep '^DEV_PLATFORM_ADMIN_PASSWORD=' .env | cut -d= -f2-)" syld syld account admin
