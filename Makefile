# The one command that runs the whole backend stack: `make up`.
# Everything it needs is generated locally and git-ignored (secrets/, certs/).

COMPOSE ?= docker compose

# Images build one at a time, so a first `make up` does not load every core and the memory with ten builds at once.
# Set PARALLEL_BUILD=1 (for example `make up PARALLEL_BUILD=1`) to build them all at once on a machine with room for it.
PARALLEL_BUILD ?= 0

.PHONY: up deploy down restart build logs ps config secrets cert backup backups restore dr-drill security-test integration-test flows-test rotation-drill outage-drill sync-broker release-check concurrency-test prune-logs upgrade-test schema-doc schema-doc-check vuln-scan clean help

up: secrets cert build ## Build and start the whole stack, bring the broker up to date with deploy/rabbitmq, then wait until it is ready
	$(COMPOSE) up -d --no-build
	@COMPOSE="$(COMPOSE)" sh scripts/sync-broker.sh
	@COMPOSE="$(COMPOSE)" sh scripts/wait-ready.sh
	@echo "backend: https://localhost:$${INGRESS_PORT:-8443} (self-signed certificate; see docs/DEPLOY.md)"

deploy: secrets cert ## Start the stack from published images (IMAGE_PREFIX in .env): pull, never build
	@grep -q '^IMAGE_PREFIX=.' .env 2>/dev/null || { echo "deploy: set IMAGE_PREFIX (and IMAGE_TAG) in .env, see .env.example" >&2; exit 1; }
	$(COMPOSE) pull
	$(COMPOSE) up -d --no-build
	@COMPOSE="$(COMPOSE)" sh scripts/sync-broker.sh
	@COMPOSE="$(COMPOSE)" sh scripts/wait-ready.sh

down: ## Stop the stack and keep its data
	$(COMPOSE) down

restart: build ## Rebuild and recreate the services, keeping data
	$(COMPOSE) up -d --no-build --force-recreate
	@COMPOSE="$(COMPOSE)" sh scripts/wait-ready.sh

build: ## Build the service images one at a time (PARALLEL_BUILD=1: all at once) without starting anything
ifeq ($(PARALLEL_BUILD),1)
	$(COMPOSE) build
else
	@for service in $$($(COMPOSE) config --services); do \
		$(COMPOSE) build $$service || exit 1; \
	done
endif

logs: ## Follow every service's log
	$(COMPOSE) logs -f

ps: ## Show service status
	$(COMPOSE) ps

config: secrets cert ## Validate and print the resolved Compose file
	$(COMPOSE) config

secrets: ## Create any missing secret (never overwrites one) and refresh the URL files derived from them
	@sh scripts/make-secrets.sh

cert: ## Create the local TLS certificate if none exists
	@sh scripts/make-cert.sh

backup: ## Take a backup now (PostgreSQL databases and avatar files) into the backups volume
	$(COMPOSE) exec -T backup backup.sh once

backups: ## List the complete backups, newest first
	@$(COMPOSE) exec -T backup backup.sh list

restore: ## DESTRUCTIVE: replace PostgreSQL and the avatar files with a backup (NAME=<backup>, default the newest; asks first)
	@COMPOSE="$(COMPOSE)" sh scripts/restore.sh $(NAME)

dr-drill: ## Disaster-recovery drill: back up, delete the database volume, restore, and prove every row and file came back
	@COMPOSE="$(COMPOSE)" sh scripts/dr-drill.sh

security-test: ## Run the negative and least-privilege checks against the running stack
	@# Rate-limit counters live in memory; start from empty ones so the suite can be repeated.
	$(COMPOSE) restart auth-service
	@COMPOSE="$(COMPOSE)" sh scripts/wait-ready.sh
	@COMPOSE="$(COMPOSE)" bash tests/security/stack-security.sh

integration-test: ## Prove gateway and Auth admission and revocation on the running stack
	@# Rate-limit counters live in memory; start from empty ones so the proof can be repeated.
	$(COMPOSE) restart auth-service
	@COMPOSE="$(COMPOSE)" sh scripts/wait-ready.sh
	cd tests/integration/gateway-auth && GOWORK=off go test -count=1 -v ./...

flows-test: ## Prove the release user flows on the running stack: registration while User Service is down, friends and blocks, presence
	@# Rate-limit counters live in memory and the run sends five registrations, Auth's limit: start from empty ones.
	$(COMPOSE) restart auth-service
	@COMPOSE="$(COMPOSE)" sh scripts/wait-ready.sh
	cd tests/integration/gateway-auth && RELEASE_FLOWS=1 GOWORK=off go test -count=1 -v -run '^TestReleaseFlows$$' ./...

concurrency-test: ## Sixteen users act at the same moment: seats, friend requests, deletions (relaxes Auth's per-address limits for the run only)
	@trap '$(COMPOSE) up -d auth-service >/dev/null 2>&1 && COMPOSE="$(COMPOSE)" sh scripts/wait-ready.sh' EXIT; \
	$(COMPOSE) -f docker-compose.yml -f docker-compose.load.yml up -d auth-service && \
	COMPOSE="$(COMPOSE)" sh scripts/wait-ready.sh && \
	( cd tests/integration/gateway-auth && CONCURRENCY_TEST=1 GOWORK=off go test -count=1 -v -run '^TestConcurrentUsers$$' ./... )

sync-broker: ## Apply deploy/rabbitmq (topology, accounts) to the running broker and check it matches (make up runs it)
	@COMPOSE="$(COMPOSE)" sh scripts/sync-broker.sh

rotation-drill: ## Prove a service credential rotates with no downtime (temporary files only)
	@COMPOSE="$(COMPOSE)" sh scripts/rotation-drill.sh

outage-drill: ## Stop PostgreSQL, RabbitMQ and each service in turn: readiness follows, everything recovers with no restart, shutdown is graceful
	@COMPOSE="$(COMPOSE)" sh scripts/outage-drill.sh

release-check: ## Run every module's tests against real dependencies, and the stack suites, and write the evidence report (release-evidence/)
	@COMPOSE="$(COMPOSE)" bash scripts/release-check.sh --stack

upgrade-test: ## Prove each database keeps its data when migrated from an old version to the newest (throwaway PostgreSQL, needs only Docker)
	@bash tests/upgrade/upgrade-test.sh

schema-doc: ## Regenerate docs/SCHEMA.md from the migrations (throwaway PostgreSQL, needs only Docker)
	@bash scripts/gen-schema-doc.sh

schema-doc-check: ## Fail if docs/SCHEMA.md is not what the migrations produce
	@bash scripts/gen-schema-doc.sh --check

vuln-scan: ## Check what the services compile against published advisories (OSV; sends module names and versions only)
	@python3 scripts/vuln-scan.py

prune-logs: ## Recreate service containers older than 13 days so no operational log outlives 14 days (run it daily; --dry-run via scripts/prune-logs.sh)
	@COMPOSE="$(COMPOSE)" sh scripts/prune-logs.sh

clean: ## Stop the stack and DELETE its data volumes (destructive)
	$(COMPOSE) down -v

help: ## List the targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-9s %s\n", $$1, $$2}'

.DEFAULT_GOAL := help
