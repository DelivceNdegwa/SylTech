from datetime import timedelta

from django.apps import AppConfig
from django.db.models import Count, Q
from django.utils import timezone

HOTSPOT_ACTIVE_WINDOW = timedelta(days=30)


def active_filter(now=None) -> Q:
    """The client's definition of an active user (it's what the Syltech tariff counts):
    PPPoE: service not expired (includes those within a week of expiry);
    hotspot: a device (MAC) that bought something in the last 30 days."""
    now = now or timezone.now()
    return (Q(kind="pppoe", expires_at__gt=now, is_disabled=False)
            | Q(kind="hotspot", subscriptions__starts_at__gte=now - HOTSPOT_ACTIVE_WINDOW))


class SubscribersConfig(AppConfig):
    default_auto_field = "django.db.models.BigAutoField"
    name = "apps.subscribers"

    def ready(self) -> None:
        from apps.security import keyring
        from apps.tenancy import limits, tariff

        from .models import Subscriber

        keyring.register(Subscriber, ["password_enc"])
        limits.register_counter("subscribers", lambda isp_id: Subscriber.objects.filter(
            active_filter(), isp_id=isp_id).values("id").distinct().count())
        limits.register_bulk_counter("subscribers", lambda ids: dict(
            Subscriber.objects.filter(active_filter(), isp_id__in=ids).values("isp_id")
            .annotate(n=Count("id", distinct=True)).values_list("isp_id", "n")))

        def by_kind(ids):
            out: dict = {}
            rows = (Subscriber.objects.filter(active_filter(), isp_id__in=ids).values("isp_id", "kind")
                    .annotate(n=Count("id", distinct=True)).values_list("isp_id", "kind", "n"))
            for isp_id, kind, n in rows:
                out.setdefault(isp_id, {})[kind] = n
            return out

        tariff.register_active_counter(by_kind)

        from apps.payments import services as payments

        from .services import fulfil_payment

        payments.register_fulfilment("subscriber", fulfil_payment)
        from .paybill import apply as paybill_payment

        payments.register_fulfilment("c2b", paybill_payment)
