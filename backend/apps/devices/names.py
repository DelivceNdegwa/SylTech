"""A friendly device name and maker from what the router knows: the DHCP hostname, and the MAC.

Most phones now use a private (randomised) MAC on Wi-Fi, so the maker usually comes from the hostname the
phone announces ("Galaxy-A14", "TECNO-SPARK-10", "iPhone"). We never guess from a private MAC.
"""

import re

_MAKERS = [  # (pattern in the hostname, maker); first match wins
    (r"galaxy|samsung|^sm-", "Samsung"), (r"iphone|ipad|macbook|imac|apple", "Apple"),
    (r"tecno", "Tecno"), (r"infinix", "Infinix"), (r"itel", "itel"), (r"redmi|xiaomi|poco|^mi-", "Xiaomi"),
    (r"huawei|honor", "Huawei"), (r"oppo", "Oppo"), (r"vivo", "Vivo"), (r"realme", "Realme"), (r"nokia", "Nokia"),
    (r"pixel", "Google"), (r"oneplus", "OnePlus"), (r"motorola|moto", "Motorola"), (r"hp-|hewlett", "HP"),
    (r"lenovo", "Lenovo"), (r"dell", "Dell"), (r"desktop-|laptop-|win-", "Windows PC"), (r"tv|bravia|roku", "TV"),
    (r"android", "Android phone"),
]


def private_mac(mac: str) -> bool:
    """Locally administered (randomised) MACs have the second bit of the first byte set: x2, x6, xA, xE."""
    return len(mac) >= 2 and mac[1].upper() in "26AE"


def maker(hostname: str) -> str:
    h = (hostname or "").lower()
    for pattern, name in _MAKERS:
        if re.search(pattern, h):
            return name
    return ""


def describe(hostname: str, mac: str) -> dict:
    name = re.sub(r"[-_]+", " ", hostname or "").strip()
    return {"device": name[:40], "maker": maker(hostname),
            "private_mac": private_mac(mac or "")}
