.DEFAULT_GOAL := help

.PHONY: help verify deploy down backup backup-list restore backup-drill qa-setup qa-smoke qa-journeys qa-suite

# One self-hosted instance: the base file plus docker-compose.prod.yml, with
# secrets in .env.prod. The project name keeps its volume apart from the
# development stack (`docker compose up`).
ENV_FILE := .env.prod
PROJECT := offbook-prod
COMPOSE := docker compose --env-file $(ENV_FILE) -p $(PROJECT) -f docker-compose.yml -f docker-compose.prod.yml

ACCEPTANCE_DIR := acceptance
export ACCEPTANCE_BASE_URL ?= http://localhost:15173
export ACCEPTANCE_API_URL ?= http://localhost:18000/api/v1
export PLAYWRIGHT_BROWSERS_PATH ?= .cache/ms-playwright
PLAYWRIGHT := OFFBOOK_ROLE=qa pnpm --dir $(ACCEPTANCE_DIR) exec playwright

help:
	@printf '%s\n' \
		'command make verify                 Run the backend checks from backend/' \
		'command make deploy                 Build and start the instance from this checkout' \
		'command make down                   Stop the instance and keep its data' \
		'command make backup                 Dump the database now (it also happens nightly and before upgrades)' \
		'command make backup-list            List the dumps' \
		'command make restore BACKUP=<file>  Replace the database with a dump (asks first)' \
		'command make backup-drill           Rehearse recovery from a lost volume on a throwaway stack' \
		'command make qa-setup               Install the browser and seed the QA personas' \
		'command make qa-journeys            Run every acceptance journey, as CI does' \
		'command make qa-smoke               Run the baseline smoke only' \
		'command make qa-suite QA_SUITE=x    Run one acceptance suite or spec'

verify:
	@$(MAKE) -C backend verify

# Create the env file on first use. An existing SESSION_SECRET is never
# replaced: it also encrypts the stored AI keys.
$(ENV_FILE):
	@cp $(ENV_FILE).example $(ENV_FILE)
	@secret="$$(openssl rand -hex 32)"; tmp="$$(mktemp)"; \
		sed "s|^SESSION_SECRET=.*|SESSION_SECRET=$$secret|" $(ENV_FILE) > "$$tmp" && mv "$$tmp" $(ENV_FILE)
	@echo "Created $(ENV_FILE) with a new SESSION_SECRET."

# The backend backs up the database itself before it applies new migrations.
deploy: $(ENV_FILE)
	GIT_SHA="$$(git rev-parse --short HEAD)" $(COMPOSE) up -d --build --wait

down: $(ENV_FILE)
	$(COMPOSE) down

backup: $(ENV_FILE)
	@$(COMPOSE) exec -T backend /app/server backup

backup-list: $(ENV_FILE)
	@$(COMPOSE) exec -T backend ls -l /backups

# BACKUP is a file on this host. Copy one out of the backups volume with
# `docker compose -p offbook-prod cp backend:/backups/<name> .`
restore: $(ENV_FILE)
	@test -f "$(BACKUP)" || { echo "Set BACKUP=<file>. See docs/ops/backup-restore.md" >&2; exit 2; }
	@printf 'This replaces the %s database with %s. Type the project name to confirm: ' "$(PROJECT)" "$(BACKUP)"; \
		read ans; [ "$$ans" = "$(PROJECT)" ] || { echo "Aborted."; exit 1; }
	@OFFBOOK_COMPOSE='$(COMPOSE)' infra/backup/restore.sh "$(BACKUP)"

backup-drill:
	@infra/backup/drill.sh

# The QA stack must already be up; see docs/QA.md.
qa-setup:
	@pnpm --dir $(ACCEPTANCE_DIR) install --frozen-lockfile
	@$(PLAYWRIGHT) install chromium
	@OFFBOOK_ROLE=qa node $(ACCEPTANCE_DIR)/fixtures/bootstrap.mjs

qa-smoke:
	@$(PLAYWRIGHT) test smoke

# QA_SHARD=1/4 runs the first quarter, as one of the CI machines does.
qa-journeys:
	@$(PLAYWRIGHT) test $(if $(QA_SHARD),--shard=$(QA_SHARD))

qa-suite:
	@test -n "$(QA_SUITE)" || { echo 'Set QA_SUITE, for example: command make qa-suite QA_SUITE=plaid' >&2; exit 2; }
	@$(PLAYWRIGHT) test "$(QA_SUITE)"
