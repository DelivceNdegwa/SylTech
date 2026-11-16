# Always target the local Docker engine, whatever `docker context use` is set to globally.
export DOCKER_CONTEXT := default
export UID := $(shell id -u)
export GID := $(shell id -g)
DC := docker compose

.PHONY: up down build logs ps migrate makemigrations shell superuser test lint lab-up lab-down demo demo-remove

up:            ## start the whole stack (http://localhost:8088)
	$(DC) up -d --build
down:
	$(DC) down
build:
	$(DC) build
logs:
	$(DC) logs -f --tail=100
ps:
	$(DC) ps
migrate:
	$(DC) run --rm migrate
makemigrations:
	$(DC) run --rm --no-deps migrate python manage.py makemigrations
shell:
	$(DC) exec api python manage.py shell
superuser:
	$(DC) exec api python manage.py createsuperuser
test:          ## tests talk to Postgres directly (test DB can't be created through PgBouncer)
	$(DC) exec -e DB_HOST=postgres -e DB_PORT=5432 api pytest
lint:
	$(DC) exec api ruff check .

demo:          ## dummy providers + routers for trying the customer journey (dev only; see docs/HOTSPOT_PORTAL.md)
	$(DC) exec api python manage.py seed_demo
demo-remove:
	$(DC) exec api python manage.py seed_demo --remove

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
