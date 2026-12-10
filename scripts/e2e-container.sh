#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"

cert_dir="$repo_root/deploy/e2e/.tls"
mkdir -p "$cert_dir"
run_id="$$"
mysql_name="report-e2e-mysql-$run_id"
mail_name="report-e2e-mailpit-$run_id"

cleanup() {
	container stop "$mail_name" >/dev/null 2>&1 || true
	container stop "$mysql_name" >/dev/null 2>&1 || true
}
trap cleanup EXIT INT TERM

wait_for_mysql() {
	local attempts=0
	while [ "$attempts" -lt 90 ]; do
		if container exec "$mysql_name" mysqladmin ping \
			-h 127.0.0.1 -ureport -preport >/dev/null 2>&1; then
			return 0
		fi
		attempts=$((attempts + 1))
		sleep 1
	done
	echo "timed out waiting for MySQL to become ready" >&2
	return 1
}

wait_for_http() {
	local url="$1"
	local attempts=0
	while [ "$attempts" -lt 90 ]; do
		if curl -fsS --max-time 2 "$url" >/dev/null 2>&1; then
			return 0
		fi
		attempts=$((attempts + 1))
		sleep 1
	done
	echo "timed out waiting for $url" >&2
	return 1
}

container system start

if [ ! -f "$cert_dir/server.crt" ] || [ ! -f "$cert_dir/server.key" ]; then
	openssl req -x509 -newkey rsa:2048 -nodes \
		-keyout "$cert_dir/server.key" \
		-out "$cert_dir/server.crt" \
		-subj "/CN=127.0.0.1" \
		-addext "subjectAltName=IP:127.0.0.1,DNS:localhost" \
		-days 365
fi

sql_dir="$repo_root/deploy/e2e/fixtures/sql"
container run --name "$mysql_name" --detach \
	--publish 13306:3306 \
	--env MYSQL_ROOT_PASSWORD=rootpass \
	--env MYSQL_DATABASE=reportdb \
	--env MYSQL_USER=report \
	--env MYSQL_PASSWORD=report \
	--volume "$sql_dir:/docker-entrypoint-initdb.d:ro" \
	docker.io/library/mysql:8.0 \
	--default-authentication-plugin=caching_sha2_password \
	--character-set-server=utf8mb4 \
	--collation-server=utf8mb4_unicode_ci

container run --name "$mail_name" --detach \
	--publish 1025:1025 \
	--publish 8025:8025 \
	--volume "$cert_dir/server.crt:/tls/server.crt:ro" \
	--volume "$cert_dir/server.key:/tls/server.key:ro" \
	docker.io/axllent/mailpit:latest \
	--smtp-tls-cert /tls/server.crt \
	--smtp-tls-key /tls/server.key \
	--smtp-auth-accept-any

wait_for_mysql
wait_for_http http://127.0.0.1:8025/api/v1/messages

REPORT_INTEGRATION=1 REPORT_E2E=1 go test -v -count=1 -tags e2e ./deploy/e2e/...
