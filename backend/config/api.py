from django.conf import settings
from ninja import NinjaAPI
from ninja.errors import AuthenticationError, ValidationError

from apps.accounts.api import platform_auth_router
from apps.accounts.api import router as auth_router
from apps.accounts.staff_api import router as staff_router
from apps.audit import api as activity_api
from apps.billing import api as billing_api
from apps.content import api as content_api
from apps.core.api import router as core_router
from apps.core.errors import ApiError
from apps.core.exports_api import router as exports_router
from apps.core.renderers import ORJSONRenderer
from apps.devices import api as devices_api
from apps.geo.api import router as geo_router
from apps.notifications.api import router as notifications_router
from apps.packages.api import router as packages_router
from apps.payments import api as payments_api
from apps.routers import setup_api as router_setup_api
from apps.routers.analytics_api import router as analytics_router
from apps.routers.api import router as routers_router
from apps.routers.platform_api import router as network_router
from apps.security.api import router as security_router
from apps.sms import api as sms_api
from apps.subscribers.analytics_api import customers_router as customers_analytics
from apps.subscribers.analytics_api import payments_router as payments_analytics
from apps.subscribers.api import router as subscribers_router
from apps.subscribers.customer_api import router as customer_router
from apps.subscribers.portal_api import router as portal_router
from apps.subscribers.vouchers_api import router as vouchers_router
from apps.support import platform_api as support_platform
from apps.support.api import router as tickets_router
from apps.tenancy.api import isp_router, platform_router, public_router
from apps.tenancy.team_api import router as team_router

api = NinjaAPI(
    title="Syltech Telecom API",
    version="1.0.0",
    urls_namespace="api-v1",
    renderer=ORJSONRenderer(),
)

api.add_router("/", core_router)
api.add_router("/auth", auth_router)
api.add_router("/platform-auth", platform_auth_router)
api.add_router("/", public_router)
api.add_router("/isp", isp_router)
api.add_router("/isp/team", team_router)
api.add_router("/platform", platform_router)
api.add_router("/platform/staff", staff_router)
api.add_router("/platform/network", network_router)
api.add_router("/routers", routers_router)
api.add_router("/", packages_router)
api.add_router("/isp/payments", payments_api.isp_router)
api.add_router("/platform/payments", payments_api.platform_router)
api.add_router("/payments", payments_api.public_router)
api.add_router("/pay", payments_api.c2b_router)  # Safaricom refuses callback paths containing "mpesa"
api.add_router("/platform/security", security_router)
api.add_router("/subscribers", subscribers_router)
api.add_router("/vouchers", vouchers_router)
api.add_router("/portal", portal_router)
api.add_router("/customer", customer_router)
api.add_router("/isp/billing", billing_api.isp_router)
api.add_router("/platform/billing", billing_api.platform_router)
api.add_router("/site", content_api.public_router)
api.add_router("/platform/content", content_api.platform_router)
api.add_router("/analytics/payments", payments_analytics)
api.add_router("/analytics/live", devices_api.router)
api.add_router("/analytics/customers", customers_analytics)
api.add_router("/analytics", analytics_router)
api.add_router("/tickets", tickets_router)
api.add_router("/isp/support", support_platform.isp_router)
api.add_router("/platform/inbox", support_platform.platform_router)
api.add_router("/exports", exports_router)
api.add_router("/isp/sms", sms_api.isp_router)
api.add_router("/platform/sms", sms_api.platform_router)
api.add_router("/notifications", notifications_router)
api.add_router("/geo", geo_router)
api.add_router("/platform/router-setup", router_setup_api.router)
api.add_router("/isp/activity", activity_api.isp_router)
api.add_router("/platform/activity", activity_api.platform_router)

if settings.DEBUG:  # stand-ins for routers and phones, for trying the customer journey locally
    from apps.core.demo_api import router as dev_router

    api.add_router("/dev", dev_router)


@api.exception_handler(ApiError)
def _api_error(request, exc: ApiError):
    return api.create_response(request, exc.as_body(), status=exc.status_code)


@api.exception_handler(AuthenticationError)
def _auth_error(request, exc):
    body = {"error": {"code": "not_authenticated", "message": "Please sign in.", "details": {}}}
    return api.create_response(request, body, status=401)


@api.exception_handler(ValidationError)
def _validation_error(request, exc: ValidationError):
    fields = {}
    for err in exc.errors:
        loc = [str(p) for p in err.get("loc", []) if p not in ("body", "data", "query", "filters")]
        msg = err.get("msg", "Invalid value").removeprefix("Value error, ")
        fields[".".join(loc) or "non_field"] = msg
    first = next(iter(fields.values()), "Invalid input.")
    body = {"error": {"code": "validation_error", "message": first, "details": {"fields": fields}}}
    return api.create_response(request, body, status=422)
