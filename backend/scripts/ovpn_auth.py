#!/usr/bin/env python3
"""OpenVPN auth-user-pass-verify (via-file): exit 0 if the router's username and password match the users file
written by apps.routers.openvpn.write_state. Standard library only; runs once per router connection."""
import hashlib
import hmac
import os
import sys

USERS = os.path.join(os.environ.get("OVPN_RUN_DIR", "/run/syltech-ovpn"), "users")


def main() -> int:
    try:
        with open(sys.argv[1]) as f:
            username, password = (f.read().splitlines() + ["", ""])[:2]
        with open(USERS) as f:
            for line in f:
                parts = line.split()
                if len(parts) == 3 and hmac.compare_digest(parts[0], username):
                    digest = hashlib.sha256((parts[1] + password).encode()).hexdigest()
                    return 0 if hmac.compare_digest(digest, parts[2]) else 1
    except (OSError, IndexError):
        pass
    return 1


if __name__ == "__main__":
    sys.exit(main())
