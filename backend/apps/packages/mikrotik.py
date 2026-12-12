"""Push an ISP's packages to a router as profiles. Runs only in router tasks, never in a request.

Hotspot packages become `/ip hotspot user profile` entries, PPPoE packages `/ppp profile` entries.
RouterOS hotspot profiles have no comment field, so Syltech records which profiles it created on each
router (`Router.package_profiles`: {kind: {package_id: profile_name}}) and only ever touches those.
The ISP's own profiles, including "default", are never changed. The sync is a full reconcile, safe
to repeat, and saves its progress even if the router drops mid-way.
"""

from librouteros.exceptions import LibRouterosError

from apps.routers import routeros

from .models import Package

MENUS = {Package.Kind.HOTSPOT: ("ip", "hotspot", "user", "profile"), Package.Kind.PPPOE: ("ppp", "profile")}


def profile_attrs(pkg: Package) -> dict:
    attrs = {"name": pkg.name, "rate-limit": pkg.bandwidth.rate_limit()}
    if pkg.kind == Package.Kind.HOTSPOT:
        attrs["shared-users"] = str(pkg.shared_users)
    else:
        attrs["only-one"] = "yes"  # one live session per PPPoE login
        if pkg.address_pool:
            attrs["remote-address"] = pkg.address_pool
    return attrs


def _stale_pool(kind, row: dict, attrs: dict) -> bool:
    """The package no longer names a pool but the router profile still has one."""
    return kind == Package.Kind.PPPOE and "remote-address" not in attrs and bool(row.get("remote-address"))


def _norm(v) -> str:
    if isinstance(v, bool):
        return "yes" if v else "no"
    return "" if v is None else str(v)


def _same(row: dict, attrs: dict) -> bool:
    return all(_norm(row.get(k)) == _norm(v) for k, v in attrs.items())


def _err(exc: Exception) -> str:
    return str(exc).split("\n")[0][:120]


def sync(router, packages: list[Package], managed: dict, api=None) -> list[str]:
    """Make the router's Syltech profiles match `packages`. Updates `managed` in place as it goes.

    Returns problems (empty = all good). Pass `api` to reuse an open router session.
    """
    if api is None:
        with routeros.session(router) as api:
            return sync(router, packages, managed, api)
    problems: list[str] = []
    for kind, menu in MENUS.items():
        wanted = [p for p in packages if p.kind == kind and p.serves(router)]
        mine: dict = managed.setdefault(kind, {})
        try:
            path = api.path(*menu)
            rows = {r.get("name"): r for r in path}
        except LibRouterosError as exc:
            if wanted:
                label = Package.Kind(kind).label
                problems.append(f"{label}: this router has no {label} menu ({_err(exc)})")
            continue
        except OSError as exc:
            raise routeros.RouterUnreachable(str(exc) or type(exc).__name__) from exc
        # PPPoE profiles hand out the addresses of the router's PPPoE server (its default profile), unless the
        # package names its own pool, so home customers always get a working address
        ppp = routeros.ppp_defaults(api) if kind == Package.Kind.PPPOE and wanted else {}
        ours = {pid: rows[name] for pid, name in mine.items() if name in rows}
        for pid in [p for p in mine if p not in ours]:
            del mine[pid]  # someone removed it on the router; re-added below if still wanted
        theirs = set(rows) - {r.get("name") for r in ours.values()}
        for pkg in wanted:
            pid, attrs = str(pkg.id), profile_attrs(pkg)
            if ppp:
                attrs = {**{k: v for k, v in ppp.items() if k != "remote-address" or not pkg.address_pool}, **attrs}
            row = ours.pop(pid, None)
            if row is None or (row.get("name") != pkg.name and pkg.name in theirs):
                if pkg.name in theirs:
                    problems.append(f'"{pkg.name}": the router already has its own profile with this '
                                    "name. Rename the package or the profile in WinBox.")
                    continue
            try:
                if row is None:
                    path.add(**attrs)
                else:
                    if not _same(row, attrs):
                        path.update(**{".id": row[".id"], **attrs})
                    if _stale_pool(kind, row, attrs):  # an empty value is ignored; unset it
                        tuple(api(f"/{'/'.join(menu)}/unset",
                                  **{".id": row[".id"], "value-name": "remote-address"}))
                mine[pid] = pkg.name
            except LibRouterosError as exc:
                problems.append(f'"{pkg.name}": {_err(exc)}')
        for pid, row in ours.items():  # deleted in Syltech, or no longer for this router
            try:
                path.remove(row[".id"])
                del mine[pid]
            except LibRouterosError as exc:
                problems.append(f'Could not remove old profile "{row.get("name")}": {_err(exc)}')
    return problems
