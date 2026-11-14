"""Push an ISP's packages to a router as profiles. Runs only in router tasks, never in a request.

Hotspot packages become `/ip hotspot user profile` entries, PPPoE packages `/ppp profile` entries.
Syltech only touches profiles whose comment starts with "syltech:<package id>", so the ISP's own
profiles (including "default") are never changed. The sync is a full reconcile: safe to repeat.
"""

from librouteros.exceptions import LibRouterosError

from apps.routers import routeros

from .models import Package

MARK = "syltech:"
MENUS = {Package.Kind.HOTSPOT: ("ip", "hotspot", "user", "profile"), Package.Kind.PPPOE: ("ppp", "profile")}


def profile_attrs(pkg: Package) -> dict:
    attrs = {"name": pkg.name, "rate-limit": pkg.bandwidth.rate_limit(), "comment": f"{MARK}{pkg.id}"}
    if pkg.kind == Package.Kind.HOTSPOT:
        attrs["shared-users"] = str(pkg.shared_users)
    else:
        attrs["only-one"] = "yes"  # one live session per PPPoE login
        if pkg.address_pool:
            attrs["remote-address"] = pkg.address_pool
    return attrs


def _same(row: dict, attrs: dict) -> bool:
    def norm(v):
        return {True: "yes", False: "no"}.get(v, str(v)) if isinstance(v, bool) else str(v)
    return all(norm(row.get(k, "")) == norm(v) for k, v in attrs.items())


def _err(exc: Exception) -> str:
    return str(exc).split("\n")[0][:120]


def sync(router, packages: list[Package]) -> list[str]:
    """Make the router's Syltech profiles match `packages`. Returns problems (empty = all good)."""
    problems: list[str] = []
    with routeros.session(router) as api:
        for kind, menu in MENUS.items():
            wanted = [p for p in packages if p.kind == kind and p.serves(router)]
            try:
                path = api.path(*menu)
                rows = list(path)
            except LibRouterosError as exc:
                if wanted:
                    label = Package.Kind(kind).label
                    problems.append(f"{kind}: this router has no {label} menu ({_err(exc)})")
                continue
            except OSError as exc:
                raise routeros.RouterUnreachable(str(exc) or type(exc).__name__) from exc
            ours = {r["comment"][len(MARK):]: r for r in rows
                    if r.get("comment", "").startswith(MARK)}
            others = {r.get("name") for r in rows if not r.get("comment", "").startswith(MARK)}
            for pkg in wanted:
                attrs = profile_attrs(pkg)
                row = ours.pop(str(pkg.id), None)
                try:
                    if row is None:
                        if pkg.name in others:
                            problems.append(f'"{pkg.name}": the router already has its own profile with '
                                            "this name. Rename the package or the router profile.")
                            continue
                        path.add(**attrs)
                    elif not _same(row, attrs):
                        path.update(**{".id": row[".id"], **attrs})
                except LibRouterosError as exc:
                    problems.append(f'"{pkg.name}": {_err(exc)}')
            for row in ours.values():  # packages deleted in Syltech (or no longer for this router)
                try:
                    path.remove(row[".id"])
                except LibRouterosError as exc:
                    problems.append(f'Could not remove old profile "{row.get("name")}": {_err(exc)}')
    return problems
