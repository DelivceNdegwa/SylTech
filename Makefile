# Always target the local Docker engine, whatever `docker context use` is set to globally.
export DOCKER_CONTEXT := default
export UID := $(shell id -u)
export GID := $(shell id -g)
DC := docker compose

.PHONY: up down build syld logs ps migrate test demo demo-remove lab-up lab-down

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

dev-admin:     ## create/update the local platform admin from DEV_PLATFORM_ADMIN_* in .env
	$(DC) exec -T api python manage.py shell -c "import os; from apps.accounts.models import User; e=os.environ['DEV_PLATFORM_ADMIN_EMAIL']; u,_=User.objects.get_or_create(email=e, defaults={'full_name':'Syltech Admin'}); u.is_staff=u.is_superuser=u.is_platform_admin=True; u.set_password(os.environ['DEV_PLATFORM_ADMIN_PASSWORD']); u.save(); print('platform admin ready:', e)"

# Change backend dependencies (the runtime image has no uv): make deps ARGS='add "httpx>=0.28"'
deps:
	docker build -q --target build -t syltech-backend-build ./backend >/dev/null
	docker run --rm -u $(UID):$(GID) -e UV_CACHE_DIR=/tmp/uvc -e UV_PROJECT_ENVIRONMENT=/tmp/venv \
		-v "$(CURDIR)/backend:/app" -w /app syltech-backend-build uv $(ARGS)
