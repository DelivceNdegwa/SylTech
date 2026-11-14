"""Turn raw RouterOS counters into the snapshot the dashboard shows (rates + deltas)."""

import time

TUNNEL_IFACE = "syltech-wg"  # our management tunnel: excluded from customer traffic


def build_snapshot(counters: dict, previous: dict | None, now: float | None = None) -> dict:
    now = now or time.time()
    prev_ifaces = {i["name"]: i for i in (previous or {}).get("interfaces", [])}
    dt = now - (previous or {}).get("sampled_at", 0)
    have_prev = previous is not None and 5 <= dt <= 900  # ignore stale/too-close baselines

    interfaces, rx_bps, tx_bps, errors_delta, errors_total, tunnel_errors_delta = [], 0, 0, 0, 0, 0
    for i in counters.get("interfaces", []):
        p = prev_ifaces.get(i["name"])
        rx = tx = err = 0
        if have_prev and p:
            # Counters reset on reboot: a negative delta means "start again", not traffic.
            rx = max(i["rx_byte"] - p.get("rx_byte", 0), 0) * 8 / dt
            tx = max(i["tx_byte"] - p.get("tx_byte", 0), 0) * 8 / dt
            err = max((i["errors"] + i["drops"]) - (p.get("errors", 0) + p.get("drops", 0)), 0)
        interfaces.append({**i, "rx_bps": int(rx), "tx_bps": int(tx), "errors_delta": err})
        if i["name"] == TUNNEL_IFACE:
            # Our management tunnel can't carry broadcasts (e.g. RouterOS neighbour discovery), so
            # its tx-error counter creeps up harmlessly. Kept for diagnostics, excluded from health.
            tunnel_errors_delta += err
            continue
        errors_total += i["errors"] + i["drops"]
        errors_delta += err
        rx_bps += int(rx)
        tx_bps += int(tx)

    clients = dict(counters.get("clients", {}))
    clients["total"] = sum(v for k, v in clients.items() if k != "total")
    return {
        "sampled_at": now,
        "clients": clients,
        "connections": counters.get("connections", 0),
        "rx_bps": rx_bps,
        "tx_bps": tx_bps,
        "errors_total": errors_total,
        "errors_delta": errors_delta,
        "tunnel_errors_delta": tunnel_errors_delta,
        "interfaces": interfaces,
    }
