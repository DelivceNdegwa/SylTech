"""WireGuard key handling and the hub interface (wg0) control.

The hub runs in the `router-gateway` container. Only code running there can call the `wg` binary;
everything else enqueues tasks on the `router` queue.
"""

import base64
import ipaddress
import os
import subprocess
from dataclasses import dataclass
from functools import lru_cache

from cryptography.hazmat.primitives.asymmetric.x25519 import X25519PrivateKey
from cryptography.hazmat.primitives.serialization import Encoding, NoEncryption, PrivateFormat, PublicFormat
from django.conf import settings

WG_INTERFACE = "wg0"


@dataclass(frozen=True)
class KeyPair:
    private: str
    public: str


def generate_keypair() -> KeyPair:
    key = X25519PrivateKey.generate()
    private = key.private_bytes(Encoding.Raw, PrivateFormat.Raw, NoEncryption())
    public = key.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)
    return KeyPair(base64.b64encode(private).decode(), base64.b64encode(public).decode())


def public_from_private(private_b64: str) -> str:
    key = X25519PrivateKey.from_private_bytes(base64.b64decode(private_b64))
    return base64.b64encode(key.public_key().public_bytes(Encoding.Raw, PublicFormat.Raw)).decode()


@lru_cache(maxsize=1)
def hub_public_key() -> str:
    return public_from_private(settings.WG_SERVER_PRIVATE_KEY)


def vpn_network() -> ipaddress.IPv4Network:
    return ipaddress.ip_network(settings.WG_VPN_SUBNET)


def hub_address() -> ipaddress.IPv4Address:
    return vpn_network().network_address + 1


def address_for_host_number(n: int) -> str:
    net = vpn_network()
    if n < 2 or n >= net.num_addresses - 1:
        raise ValueError("VPN address pool exhausted")
    return str(net.network_address + n)


# ---- hub control (router-gateway container only) ----------------------------------------------

def _wg(*args: str, stdin: str | None = None) -> str:
    result = subprocess.run(["wg", *args], input=stdin, capture_output=True, text=True, timeout=10,
                            check=True)
    return result.stdout


def hub_available() -> bool:
    return os.path.exists(f"/sys/class/net/{WG_INTERFACE}")


def set_peer(public_key: str, vpn_ip: str, endpoint: str = "") -> None:
    """Add/update a peer. The hub doesn't dial routers (no endpoint): routers dial in every 25 s by themselves,
    and a hub that dials first after a restart can leave a stale port mapping on the host that keeps the router's
    packets from reaching the new gateway (seen after deploys). `endpoint` stays for tests and manual use."""
    args = ["set", WG_INTERFACE, "peer", public_key, "allowed-ips", f"{vpn_ip}/32"]
    if endpoint:
        args += ["endpoint", endpoint, "persistent-keepalive", "25"]
    _wg(*args)


def remove_peer(public_key: str) -> None:
    _wg("set", WG_INTERFACE, "peer", public_key, "remove")


def configured_peers() -> set[str]:
    return set(filter(None, _wg("show", WG_INTERFACE, "peers").split()))


@dataclass(frozen=True)
class PeerState:
    endpoint: str  # "" if the peer has never connected
    latest_handshake: int  # unix time, 0 = never


def peer_states() -> dict[str, PeerState]:
    """public key -> endpoint + last handshake, from `wg show wg0 dump`."""
    out: dict[str, PeerState] = {}
    for line in _wg("show", WG_INTERFACE, "dump").splitlines()[1:]:  # first line is the interface
        cols = line.split("\t")
        if len(cols) >= 5:
            endpoint = "" if cols[2] == "(none)" else cols[2]
            out[cols[0]] = PeerState(endpoint=endpoint, latest_handshake=int(cols[4]))
    return out
