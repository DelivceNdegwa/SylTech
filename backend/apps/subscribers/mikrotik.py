"""Put subscribers on a router: PPPoE accounts as `/ppp secret` (on every PPPoE router), hotspot customers as
`/ip hotspot user` named by their login code, with the same code as the password. No MAC lock, so the code works on
any device (the package's profile caps how many at once); the portal signs devices in with it. Customers made
before login codes existed keep a MAC-named user. Runs inside the router sync task, after package profiles exist.

Syltech only touches entries whose comment is "syltech:<subscriber id>". Expired or switched-off
customers stay on the router but disabled (renewing is instant), and their live session is cut.
"""

from librouteros.exceptions import LibRouterosError

from .models import Subscriber

MARK = "syltech:"
MENUS = {Subscriber.Kind.PPPOE: ("ppp", "secret"), Subscriber.Kind.HOTSPOT: ("ip", "hotspot", "user")}
ACTIVE = {  # live sessions, and the field that names the account
    Subscriber.Kind.PPPOE: (("ppp", "active"), "name"),
    Subscriber.Kind.HOTSPOT: (("ip", "hotspot", "active"), "user"),
}


def desired(router) -> dict[str, list[Subscriber]]:
    from django.db.models import Q

    from apps.routers.models import Router

    out: dict[str, list[Subscriber]] = {Subscriber.Kind.PPPOE: [], Subscriber.Kind.HOTSPOT: []}
    from apps.core.demo import SAMPLE

    base = (Subscriber.objects.filter(isp_id=router.isp_id, package__isnull=False).exclude(notes=SAMPLE)
            .select_related("package"))
    if router.mode in (Router.Mode.PPPOE, Router.Mode.BOTH):
        # every PPPoE login is on every PPPoE router, so a customer connects through whichever reaches them
        # (Subscriber.router only records where they were last seen)
        out[Subscriber.Kind.PPPOE] = list(base.filter(kind=Subscriber.Kind.PPPOE))
    if router.mode in (Router.Mode.HOTSPOT, Router.Mode.BOTH):
        out[Subscriber.Kind.HOTSPOT] = list(base.filter(Q(router__isnull=True) | Q(router=router),
                                                        kind=Subscriber.Kind.HOTSPOT))
    return out


def _profile(router, sub: Subscriber) -> str:
    kind = "pppoe" if sub.kind == Subscriber.Kind.PPPOE else "hotspot"
    return (router.package_profiles or {}).get(kind, {}).get(str(sub.package_id)) or sub.package.name


def attrs_for(router, sub: Subscriber) -> dict:
    a = {"name": sub.login_name, "profile": _profile(router, sub), "comment": f"{MARK}{sub.pk}",
         "disabled": "no" if sub.online_allowed else "yes"}
    if sub.kind == Subscriber.Kind.PPPOE:
        a.update({"password": sub.password, "service": "pppoe"})
        if sub.mac_address:
            a["caller-id"] = sub.mac_address
    elif sub.username:
        a["password"] = sub.username
        cap = sub.package.data_limit_mb
        a["limit-bytes-total"] = str(cap * 1024 * 1024) if cap else "0"
    else:
        a["mac-address"] = sub.mac_address
        cap = sub.package.data_limit_mb
        a["limit-bytes-total"] = str(cap * 1024 * 1024) if cap else "0"
    return a


def _norm(v) -> str:
    if isinstance(v, bool):
        return "yes" if v else "no"
    return "" if v is None else str(v)


def _same(key: str, have, want) -> bool:
    if key == "limit-bytes-total" and _norm(have) in ("", "0") and _norm(want) in ("", "0"):
        return True  # RouterOS doesn't report a zero (unlimited) cap
    return _norm(have) == _norm(want)


def _err(exc) -> str:
    return str(exc).split("\n")[0][:100]


def sync(router, api) -> list[str]:
    problems: list[str] = []
    want = desired(router)
    for kind, menu in MENUS.items():
        path = api.path(*menu)
        try:
            rows = list(path)
        except LibRouterosError as exc:
            if want[kind]:
                problems.append(f"{kind}: {_err(exc)}")
            continue
        ours = {r["comment"][len(MARK):]: r for r in rows if str(r.get("comment", "")).startswith(MARK)}
        theirs = {r.get("name") for r in rows if not str(r.get("comment", "")).startswith(MARK)}
        cut: list[str] = []
        for sub in want[kind]:
            a = attrs_for(router, sub)
            row = ours.pop(str(sub.pk), None)
            try:
                if row is None:
                    if a["name"] in theirs:
                        problems.append(f'"{a["name"]}" already exists on the router and isn\'t managed by Syltech.')
                        continue
                    path.add(**a)
                    continue
                changed = {k: v for k, v in a.items() if not _same(k, row.get(k), v)}
                if changed:
                    path.update(**{".id": row[".id"], **changed})
                if sub.kind == Subscriber.Kind.PPPOE and not sub.mac_address and row.get("caller-id"):
                    tuple(api("/ppp/secret/unset", **{".id": row[".id"], "value-name": "caller-id"}))
                if "mac-address" not in a and _norm(row.get("mac-address")) not in ("", "00:00:00:00:00:00") \
                        and sub.kind == Subscriber.Kind.HOTSPOT:  # moved to a login code: lift the old MAC lock
                    tuple(api("/ip/hotspot/user/unset", **{".id": row[".id"], "value-name": "mac-address"}))
                if a["disabled"] == "yes" and _norm(row.get("disabled")) != "yes":
                    cut.append(a["name"])  # just switched off: end the live session too
            except LibRouterosError as exc:
                problems.append(f'"{a["name"]}": {_err(exc)}')
        for row in ours.values():  # deleted in Syltech, or moved to another router
            try:
                path.remove(row[".id"])
                cut.append(row.get("name", ""))
            except LibRouterosError as exc:
                problems.append(f'Could not remove "{row.get("name")}": {_err(exc)}')
        if cut:
            _disconnect(api, kind, set(cut))
    return problems


def _disconnect(api, kind: str, names: set[str]) -> None:
    menu, field = ACTIVE[kind]
    try:
        active = api.path(*menu)
        for s in list(active):
            if s.get(field) in names:
                active.remove(s[".id"])
    except LibRouterosError:
        pass  # the service may not be running on this router; nothing to cut
