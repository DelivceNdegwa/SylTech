"""Demo providers for development: dummy ISPs with routers that have no device behind them, so the
customer journey (find a provider, open its hotspot page, pay or use a voucher, get online) can be
tried end to end without hardware or real M-Pesa.

Only ever active with DEBUG on. Demo ISPs are the ones whose workspace ID starts with "demo-";
`manage.py seed_demo` creates them and `manage.py seed_demo --remove` deletes them.
"""

from django.conf import settings

PREFIX = "demo-"

# Sample data added to a real development workspace (`seed_demo --sample-data <slug>`). Customers carry it
# in `notes`, packages in `description`, payments in meta["sample"]. Router syncs skip anything tagged, so
# sample customers and packages never reach a real router.
SAMPLE = "SAMPLE (seed_demo)"


def enabled() -> bool:
    return bool(settings.DEBUG)


def is_demo_isp(isp) -> bool:
    slug = isp if isinstance(isp, str) else getattr(isp, "slug", "")
    return enabled() and bool(slug) and slug.startswith(PREFIX)
