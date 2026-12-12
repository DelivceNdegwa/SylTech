#!/bin/sh
# On the owner's computer (systemd user timer, hourly and after start-up): copy new database dumps and the server's
# .env (the encryption keys; without it stored M-Pesa/SMS keys can't be read) into ~/Backups/syltech.
# Settings in ~/.config/syltech-backup.conf:  HOST=<server ip>  KEY=<ssh key path>  (KEEP=60 dumps by default)
set -eu
CONF="$HOME/.config/syltech-backup.conf"
[ -f "$CONF" ] || { echo "No $CONF yet: nothing to pull."; exit 0; }
. "$CONF"
KEEP=${KEEP:-60}
DEST="$HOME/Backups/syltech"
mkdir -p "$DEST/db" "$DEST/env"
chmod 700 "$DEST" "$DEST/env"
SSH="ssh -i $KEY -o BatchMode=yes -o ConnectTimeout=15 -o StrictHostKeyChecking=accept-new"
if ! $SSH "ubuntu@$HOST" true 2>/dev/null; then
  echo "Server $HOST not reachable (offline here, or the server is down): will try again next run."
  exit 0
fi
$SSH "ubuntu@$HOST" "mkdir -p /opt/syltech/backups"
rsync -a --ignore-existing --exclude '.*' -e "$SSH" "ubuntu@$HOST:/opt/syltech/backups/" "$DEST/db/"
# .env: keep a dated copy whenever it changes
NEW="$DEST/env/.env.latest.new"
$SSH "ubuntu@$HOST" "cat /opt/syltech/.env" > "$NEW"
chmod 600 "$NEW"
if [ -s "$NEW" ] && ! cmp -s "$NEW" "$DEST/env/.env.latest" 2>/dev/null; then
  cp "$NEW" "$DEST/env/.env-$(date -u +%Y%m%d-%H%M)"
  mv "$NEW" "$DEST/env/.env.latest"
else
  rm -f "$NEW"
fi
ls -1t "$DEST"/db/syltech-*.dump 2>/dev/null | tail -n +$((KEEP + 1)) | xargs -r rm -f
echo "Pulled: $(ls -1t "$DEST"/db/syltech-*.dump 2>/dev/null | head -1)"
