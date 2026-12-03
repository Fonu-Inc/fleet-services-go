SHELL := /bin/bash

IMAGE_REPO ?= truckmoov
IMAGE_TAG ?= local
LOCAL_PLATFORM ?= linux/amd64
PUSH_PLATFORMS ?= linux/amd64,linux/arm64

# Pinned images for the migration integration tests. Bump deliberately: the
# tests assert PostgreSQL catalog behaviour and TimescaleDB policy semantics.
POSTGRES_TEST_IMAGE ?= postgres:16.4
TIMESCALE_TEST_IMAGE ?= timescale/timescaledb:2.17.2-pg16

.PHONY: dev run-notification run-tracking run-dispatch fmt vet test-db proto hooks \
	docker-build-local docker-build-dispatch docker-build-notification docker-build-tracking \
	docker-buildx-push docker-buildx-push-dispatch docker-buildx-push-notification docker-buildx-push-tracking

hooks:
	@# Hooks under .git/hooks are not version-controlled, so this points git at
	@# the tracked .githooks directory instead. Run once per clone.
	git config core.hooksPath .githooks
	@echo "commit-msg hook installed: commits must follow Conventional Commits"

dev:
	@# Keep the three Go HTTP services available together for local gateway/docs work.
	@trap 'kill 0' EXIT INT TERM; \
		go run ./cmd/notification & \
		go run ./cmd/tracking & \
		go run ./cmd/dispatch & \
		wait

run-notification:
	go run ./cmd/notification

run-tracking:
	go run ./cmd/tracking

run-dispatch:
	go run ./cmd/dispatch

fmt:
	gofmt -w ./cmd ./pkg

vet:
	go vet ./...

# Runs the migration integration tests against throwaway databases. Nothing here
# touches a configured environment: the containers are started for this run,
# the tests are handed their connection strings explicitly, and both containers
# are removed afterwards.
#
# Both images run a temporary init server (unix socket only) while they create
# the database and template, then stop it and start the real server. A probe
# that catches the temporary server succeeds and the next connection is reset,
# so readiness is only accepted once the real server answers over TCP, twice in
# a row, and a connection from the host works the way go test will connect.
test-db:
	@set -euo pipefail; \
	pg=$$(docker run -d --rm -e POSTGRES_USER=test -e POSTGRES_PASSWORD=test -e POSTGRES_DB=test -p 127.0.0.1::5432 $(POSTGRES_TEST_IMAGE)); \
	ts=$$(docker run -d --rm -e POSTGRES_USER=test -e POSTGRES_PASSWORD=test -e POSTGRES_DB=telemetry -p 127.0.0.1::5432 $(TIMESCALE_TEST_IMAGE)); \
	trap 'docker rm -f $$pg $$ts >/dev/null 2>&1 || true' EXIT; \
	pg_port=$$(docker port $$pg 5432/tcp | sed -n 1p | sed 's/.*://'); \
	ts_port=$$(docker port $$ts 5432/tcp | sed -n 1p | sed 's/.*://'); \
	deadline=$$((SECONDS + 60)); \
	dump_logs() { for c in $$pg $$ts; do echo "--- docker logs $$c ---"; docker logs "$$c" 2>&1 | tail -n 60; done; }; \
	wait_ready() { \
		local name=$$1 db=$$2 strikes=0; \
		until [ $$SECONDS -ge $$deadline ]; do \
			if docker exec "$$name" pg_isready -h 127.0.0.1 -U test -d "$$db" >/dev/null 2>&1; then \
				strikes=$$((strikes + 1)); \
				if [ $$strikes -ge 2 ]; then return 0; fi; \
			else \
				strikes=0; \
			fi; \
			sleep 1; \
		done; \
		return 1; \
	}; \
	wait_host() { \
		local port=$$1 db=$$2; \
		until [ $$SECONDS -ge $$deadline ]; do \
			if command -v psql >/dev/null 2>&1; then \
				PGPASSWORD=test PGCONNECT_TIMEOUT=2 psql -h 127.0.0.1 -p "$$port" -U test -d "$$db" -tAc 'select 1' >/dev/null 2>&1 && return 0; \
			elif (exec 3<>"/dev/tcp/127.0.0.1/$$port") 2>/dev/null; then \
				return 0; \
			fi; \
			sleep 1; \
		done; \
		return 1; \
	}; \
	echo "waiting for test databases"; \
	if ! wait_ready $$pg test || ! wait_ready $$ts telemetry || ! wait_host $$pg_port test || ! wait_host $$ts_port telemetry; then \
		echo "test databases were not ready within 60s" >&2; \
		dump_logs >&2; \
		exit 1; \
	fi; \
	echo "postgres on $$pg_port, timescaledb on $$ts_port"; \
	MIGRATION_TEST_PG_DSN="postgres://test:test@127.0.0.1:$$pg_port/test?sslmode=disable" \
	MIGRATION_TEST_TIMESCALE_DSN="postgres://test:test@127.0.0.1:$$ts_port/telemetry?sslmode=disable" \
	go test -tags integration -count=1 -timeout 10m ./pkg/db/...

proto:
	@echo "Proto generation placeholder. Use buf or protoc when toolchain is installed."

docker-build-local: docker-build-dispatch docker-build-notification docker-build-tracking

docker-build-dispatch:
	docker build --platform $(LOCAL_PLATFORM) -f Dockerfile.dispatch -t $(IMAGE_REPO)/dispatch:$(IMAGE_TAG) .

docker-build-notification:
	docker build --platform $(LOCAL_PLATFORM) -f Dockerfile.notification -t $(IMAGE_REPO)/notification:$(IMAGE_TAG) .

docker-build-tracking:
	docker build --platform $(LOCAL_PLATFORM) -f Dockerfile.tracking -t $(IMAGE_REPO)/tracking:$(IMAGE_TAG) .

docker-buildx-push: docker-buildx-push-dispatch docker-buildx-push-notification docker-buildx-push-tracking

docker-buildx-push-dispatch:
	docker buildx build --platform $(PUSH_PLATFORMS) -f Dockerfile.dispatch -t $(IMAGE_REPO)/dispatch:$(IMAGE_TAG) --push .

docker-buildx-push-notification:
	docker buildx build --platform $(PUSH_PLATFORMS) -f Dockerfile.notification -t $(IMAGE_REPO)/notification:$(IMAGE_TAG) --push .

docker-buildx-push-tracking:
	docker buildx build --platform $(PUSH_PLATFORMS) -f Dockerfile.tracking -t $(IMAGE_REPO)/tracking:$(IMAGE_TAG) --push .
