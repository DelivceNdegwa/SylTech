"""GET /exports/<table>: a CSV of one dashboard table (see exports.py)."""

from django.http import StreamingHttpResponse
from django.utils import timezone
from ninja import Router

from apps.accounts import roles
from apps.accounts.auth import get_tenant, jwt_auth
from apps.audit import services as audit
from apps.core.errors import NotFound, PermissionDenied
from apps.core.ratelimit import check_rate_limit

from .exports import EXPORTS, stream

router = Router(tags=["exports"], auth=jwt_auth)


@router.get("/{name}")
def export(request, name: str):
    ctx = get_tenant(request)
    if name not in EXPORTS:
        raise NotFound("No such table.")
    path, build = EXPORTS[name]
    if not roles.isp_allowed(ctx.role, "GET", path):
        raise PermissionDenied("Your role doesn't include this table.", code="role_forbidden")
    if name == "vouchers" and not (ctx.isp.addons or {}).get("vouchers"):
        raise NotFound("Vouchers are off.")
    check_rate_limit("export", f"{ctx.isp.pk}:{ctx.user.pk}", limit=30, window_seconds=600)
    params = {k: v[:120] for k, v in request.GET.items()}
    header, rows = build(ctx.isp, params)
    audit.record("isp.export", request=request, isp=ctx.isp, actor=ctx.user, payload={"table": name, "filters": params})
    filename = f"{ctx.isp.slug}-{name}-{timezone.localdate():%Y-%m-%d}.csv"
    resp = StreamingHttpResponse(stream(header, rows), content_type="text/csv; charset=utf-8")
    resp["Content-Disposition"] = f'attachment; filename="{filename}"'
    resp["Cache-Control"] = "no-store"
    return resp
