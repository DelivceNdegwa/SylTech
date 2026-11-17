"""GET /exports/<table>: a CSV of one dashboard table (see exports.py)."""

from django.http import FileResponse, HttpResponse, StreamingHttpResponse
from django.utils import timezone
from ninja import Router

from apps.accounts import roles
from apps.accounts.auth import get_tenant, jwt_auth
from apps.audit import services as audit
from apps.core.errors import NotFound, PermissionDenied
from apps.core.ratelimit import check_rate_limit

from .exports import EXPORTS, excel, pdf, stream

router = Router(tags=["exports"], auth=jwt_auth)


@router.get("/{name}")
def export(request, name: str):
    ctx = get_tenant(request)
    if name not in EXPORTS:
        raise NotFound("No such table.")
    path, build, title = EXPORTS[name]
    if not roles.isp_allowed(ctx.role, "GET", path):
        raise PermissionDenied("Your role doesn't include this table.", code="role_forbidden")
    if name == "vouchers" and not (ctx.isp.addons or {}).get("vouchers"):
        raise NotFound("Vouchers are off.")
    check_rate_limit("export", f"{ctx.isp.pk}:{ctx.user.pk}", limit=30, window_seconds=600)
    params = {k: v[:120] for k, v in request.GET.items() if k != "format"}
    fmt = request.GET.get("format", "csv")
    if fmt not in ("csv", "xlsx", "pdf"):
        raise NotFound("Choose csv, xlsx or pdf.")
    header, rows = build(ctx.isp, {**params, "_viewer": request.auth})  # who is downloading (activity names)
    audit.record("isp.export", request=request, isp=ctx.isp, actor=ctx.user,
                 payload={"table": name, "format": fmt, "filters": params})
    filename = f"{ctx.isp.slug}-{name}-{timezone.localdate():%Y-%m-%d}.{fmt}"
    now = timezone.localtime()
    shown = ", ".join(f"{k}: {v}" for k, v in params.items() if v)
    report = f"{ctx.isp.name} · {title}"
    subtitle = f"Downloaded {now:%d %b %Y, %H:%M} by {ctx.user.full_name or ctx.user.email}" + (
        f" · Filters: {shown}" if shown else "")
    if fmt == "xlsx":
        resp = FileResponse(excel(header, rows, title=title, subtitle=f"{report} · {subtitle}"), as_attachment=True,
                            filename=filename,
                            content_type="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
    elif fmt == "pdf":
        resp = HttpResponse(pdf(header, rows, title=report, subtitle=subtitle), content_type="application/pdf")
        resp["Content-Disposition"] = f'attachment; filename="{filename}"'
    else:
        resp = StreamingHttpResponse(stream(header, rows), content_type="text/csv; charset=utf-8")
        resp["Content-Disposition"] = f'attachment; filename="{filename}"'
    resp["Cache-Control"] = "no-store"
    return resp
