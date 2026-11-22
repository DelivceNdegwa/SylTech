from django.apps import AppConfig


class BillingConfig(AppConfig):
    default_auto_field = "django.db.models.BigAutoField"
    name = "apps.billing"

    def ready(self) -> None:
        from apps.payments import services as payments

        from . import services

        payments.register_fulfilment("isp_invoice", services.payment_succeeded)
        payments.register_failure("isp_invoice", services.payment_failed)
        payments.register_fulfilment("platform_c2b", services.platform_paybill)
