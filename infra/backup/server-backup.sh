#!/bin/sh
# On the server (cron, every 6 hours): a compressed dump of the database into /opt/syltech/backups, keeping the
# newest 28 (7 days). This machine never sends them anywhere: infra/backup/pull-backups.sh on the owner's computer
# fetches them over SSH whenever that computer is on.
set -eu
APP=/opt/syltech
OUT=$APP/backups
mkdir -p "$OUT"
cd "$APP"
POSTGRES_USER=$(sed -n 's/^POSTGRES_USER=//p' .env)
POSTGRES_DB=$(sed -n 's/^POSTGRES_DB=//p' .env)
STAMP=$(date -u +%Y%m%d-%H%M)
TMP="$OUT/.syltech-$STAMP.dump.part"
docker compose -f docker-compose.prod.yml exec -T postgres \
  pg_dump -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Fc -Z 6 > "$TMP"
mv "$TMP" "$OUT/syltech-$STAMP.dump"   # only complete dumps get the real name, so a pull never takes half a file
ls -1t "$OUT"/syltech-*.dump | tail -n +29 | xargs -r rm -f
