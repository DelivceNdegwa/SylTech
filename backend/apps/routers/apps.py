from django.apps import AppConfig
from django.db.models import Count


class RoutersConfig(AppConfig):
    default_auto_field = "django.db.models.BigAutoField"
    name = "apps.routers"

    def ready(self) -> None:
        from apps.tenancy import limits

        from .models import Router

        limits.register_counter("routers", lambda isp_id: Router.objects.filter(isp_id=isp_id).count())
        limits.register_bulk_counter("routers", lambda ids: dict(
            Router.objects.filter(isp_id__in=ids).values("isp_id").annotate(n=Count("id"))
            .values_list("isp_id", "n")))
