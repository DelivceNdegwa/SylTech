#!/bin/sh
# Router gateway: brings up the WireGuard hub (wg0), loads peers from the database, then runs the
# Celery worker for the `router` queue inside this network namespace (so it can reach 10.66.x.x).
set -eu

: "${WG_SERVER_PRIVATE_KEY:?WG_SERVER_PRIVATE_KEY is required}"
WG_VPN_SUBNET="${WG_VPN_SUBNET:-10.66.0.0/16}"
WG_LISTEN_PORT="${WG_LISTEN_PORT:-51820}"
HUB_IP="$(python -c "import ipaddress,os;n=ipaddress.ip_network(os.environ.get('WG_VPN_SUBNET','10.66.0.0/16'));print(n.network_address+1)")"
PREFIX="${WG_VPN_SUBNET#*/}"

if ! ip link show wg0 >/dev/null 2>&1; then
  ip link add wg0 type wireguard
fi
umask 077
printf '%s' "$WG_SERVER_PRIVATE_KEY" > /run/wg0.key
wg set wg0 listen-port "$WG_LISTEN_PORT" private-key /run/wg0.key
rm -f /run/wg0.key
ip address replace "$HUB_IP/$PREFIX" dev wg0
ip link set wg0 up
echo "WireGuard hub up: $HUB_IP/$PREFIX listening on udp/$WG_LISTEN_PORT"

python manage.py shell -c "from apps.routers.tasks import sync_peers; print('peers:', sync_peers())"

exec celery -A config worker -l info -Q router -n "gateway@%h" --concurrency "${GATEWAY_CONCURRENCY:-8}"
