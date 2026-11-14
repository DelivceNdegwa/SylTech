from django.core.cache import cache
from django.db import connection
from ninja import Router, Schema

router = Router(tags=["health"])


class HealthOut(Schema):
    status: str
    database: bool
    cache: bool


@router.get("/health", response={200: HealthOut, 503: HealthOut}, auth=None)
def health(request):
    """Liveness + dependency check used by Docker and the load balancer."""
    db_ok = cache_ok = False
    try:
        with connection.cursor() as cursor:
            cursor.execute("SELECT 1")
        db_ok = True
    except Exception:
        pass
    try:
        cache.set("healthcheck", "1", timeout=5)
        cache_ok = cache.get("healthcheck") == "1"
    except Exception:
        pass
    ok = db_ok and cache_ok
    body = {"status": "ok" if ok else "degraded", "database": db_ok, "cache": cache_ok}
    return (200 if ok else 503), body
