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

# ---- OpenVPN hub for RouterOS 6 (TCP; see apps/routers/openvpn.py) ----------------------------------------
OVPN_RUN_DIR="${OVPN_RUN_DIR:-/run/syltech-ovpn}"
OVPN_SUBNET="${OVPN_SUBNET:-10.67.0.0/16}"
OVPN_PORT="${OVPN_PORT:-1194}"
export OVPN_RUN_DIR OVPN_SUBNET OVPN_PORT
mkdir -p "$OVPN_RUN_DIR/ccd"
# A fresh self-signed server certificate each start: RouterOS 6 can't verify it against a CA anyway, so there is
# nothing to keep. Diffie-Hellman uses the standard RFC 7919 group (no slow generation).
if [ ! -f "$OVPN_RUN_DIR/server.key" ]; then
  openssl req -x509 -newkey rsa:2048 -nodes -days 3650 -subj "/CN=syltech-hub" \
    -keyout "$OVPN_RUN_DIR/server.key" -out "$OVPN_RUN_DIR/server.crt" 2>/dev/null
  openssl genpkey -genparam -algorithm DH -pkeyopt group:ffdhe2048 -out "$OVPN_RUN_DIR/dh.pem" 2>/dev/null
fi
OVPN_NET="$(python -c "import ipaddress,os;n=ipaddress.ip_network(os.environ['OVPN_SUBNET']);print(n.network_address, n.netmask)")"
cat > "$OVPN_RUN_DIR/server.conf" <<CONF
port $OVPN_PORT
proto tcp-server
dev tun-syltech
dev-type tun
topology subnet
server $OVPN_NET
ccd-exclusive
client-config-dir $OVPN_RUN_DIR/ccd
ca $OVPN_RUN_DIR/server.crt
cert $OVPN_RUN_DIR/server.crt
key $OVPN_RUN_DIR/server.key
dh $OVPN_RUN_DIR/dh.pem
# RouterOS 6: username/password, no client certificate, no cipher negotiation (fixed AES-256-CBC + SHA1)
verify-client-cert none
username-as-common-name
script-security 2
# full interpreter path: OpenVPN runs scripts without PATH
auth-user-pass-verify "/usr/local/bin/python3 /app/scripts/ovpn_auth.py" via-file
setenv OVPN_RUN_DIR $OVPN_RUN_DIR
data-ciphers AES-256-CBC:AES-128-CBC:AES-256-GCM
data-ciphers-fallback AES-256-CBC
auth SHA1
tls-version-min 1.0
tls-cipher DEFAULT:@SECLEVEL=0
keepalive 10 60
persist-key
persist-tun
status $OVPN_RUN_DIR/status.log 10
status-version 2
management $OVPN_RUN_DIR/mgmt.sock unix
verb 3
CONF

python manage.py shell -c "from apps.routers.tasks import sync_peers; print('peers:', sync_peers())"

openvpn --config "$OVPN_RUN_DIR/server.conf" --daemon syltech-ovpn --log "$OVPN_RUN_DIR/openvpn.log"
sleep 2
if [ -d "/sys/class/net/tun-syltech" ]; then
  echo "OpenVPN hub up: $OVPN_SUBNET listening on tcp/$OVPN_PORT"
else
  echo "OpenVPN hub FAILED to start (RouterOS 6 routers can't connect; WireGuard is unaffected):"
  tail -5 "$OVPN_RUN_DIR/openvpn.log" || true
fi

exec celery -A config worker -l info -Q router -n "gateway@%h" --concurrency "${GATEWAY_CONCURRENCY:-8}"
