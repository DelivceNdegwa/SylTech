#!/bin/sh
# Prepares the data folder on the first start (the part of the official image's entrypoint we use), then runs Postgres.
# Needs POSTGRES_USER, POSTGRES_PASSWORD and POSTGRES_DB the first time; later starts ignore them.
set -eu

if [ "$(id -u)" = 0 ]; then
	mkdir -p "$PGDATA" /run/postgresql
	# Only the top folder: a recursive chown would walk the whole database on every start.
	chown postgres:postgres "$PGDATA" /run/postgresql
	chmod 700 "$PGDATA"
	exec su-exec postgres "$0" "$@"
fi

if [ ! -s "$PGDATA/PG_VERSION" ]; then
	: "${POSTGRES_USER:?first start needs POSTGRES_USER}"
	: "${POSTGRES_PASSWORD:?first start needs POSTGRES_PASSWORD}"
	: "${POSTGRES_DB:=$POSTGRES_USER}"
	pw=$(mktemp)
	printf '%s' "$POSTGRES_PASSWORD" > "$pw"
	initdb -D "$PGDATA" -U "$POSTGRES_USER" --pwfile="$pw" -E UTF8 --locale=en_US.utf8 \
		--auth-local=trust --auth-host=scram-sha-256
	rm -f "$pw"
	echo "listen_addresses = '*'" >> "$PGDATA/postgresql.conf"
	echo "host all all all scram-sha-256" >> "$PGDATA/pg_hba.conf"
	if [ "$POSTGRES_DB" != postgres ]; then
		pg_ctl -D "$PGDATA" -w -o "-c listen_addresses=''" start
		# :"db" makes psql quote the name as an identifier: no SQL is built from the variable's text.
		echo 'CREATE DATABASE :"db"' | psql -v ON_ERROR_STOP=1 -v db="$POSTGRES_DB" -U "$POSTGRES_USER" -d postgres -q
		pg_ctl -D "$PGDATA" -w -m fast stop
	fi
	echo "entrypoint: new database ready"
fi

exec "$@"
