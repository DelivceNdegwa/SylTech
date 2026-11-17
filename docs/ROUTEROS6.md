# RouterOS 6 support

RouterOS 6 has no WireGuard, so those routers reach Syltech through an **OpenVPN** hub (TCP 1194) that runs in
the `router-gateway` container next to the WireGuard hub. ISPs don't choose: the setup script picks.

## The one-paste starter
`script.starter()` is one line that works on 6 and 7. It reads `/system resource get version`, downloads
`/api/v1/routers/setup/<token>/<major>.rsc` (private link: signed, 7 days, dies when credentials are replaced;
rate-limited; audited as `router.setup_downloaded`) and `/import`s it. The download moves the router to the
matching tunnel. "Paste the full script instead" (RouterOS 7 / 6) is the fallback for routers that can't download
(no DNS, very old RouterOS 6, HTTPS problems).

## Addresses
Same host number, sister networks: WireGuard `10.66.x.y` (hub `.0.1`), OpenVPN `10.67.x.y` (hub `10.67.0.1`).
Switching tunnels keeps the host number (`openvpn.switch_tunnel`).

## Hub (gateway container)
`scripts/gateway-entrypoint.sh` writes `server.conf`, a fresh self-signed cert (RouterOS 6 can't verify CAs) and the
RFC 7919 DH group, then starts OpenVPN. Per router: username `syltech-<id>`, password (encrypted in the DB), fixed
address via `ccd/` (`ccd-exclusive`: unknown logins get nothing). `users` holds salted SHA-256 hashes only;
`scripts/ovpn_auth.py` checks them. `tasks.sync_openvpn` rewrites both from the database; removed routers are
kicked through the management socket. `poll_handshakes` reads the status file: connected = just seen.

RouterOS 6 specifics: TCP only, AES-256-CBC + SHA1, no cipher negotiation (`data-ciphers-fallback`), TLS 1.2
works on 6.49. API login needs 6.43+ (older: upgrade to 6.49 long-term).

## Tested
RouterOS 6.49.23 CHR in the lab (`chr6`, `make lab-up`): starter → download → OpenVPN up in under 20 s → Syltech
logs in through the tunnel, reads model/version and syncs hotspot users. Not yet tried: a real RouterOS 6 router
fetching over HTTPS from staging (Caddy's certificate is ECDSA; if 6.x fetch can't negotiate it, the full-script
fallback covers it).

Ports: UDP 51820 (WireGuard), TCP 1194 (OpenVPN): both in `infra/terraform` and `docker-compose.prod.yml`.
Guides: "RouterOS 6 or 7?" and "My router won't connect to Syltech" (Site content).
