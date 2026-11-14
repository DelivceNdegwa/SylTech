from django.apps import AppConfig


class PaymentsConfig(AppConfig):
    default_auto_field = "django.db.models.BigAutoField"
    name = "apps.payments"

    def ready(self) -> None:
        from apps.security import keyring

        from .models import KopoKopoConfig, MpesaConfig

        for model in (MpesaConfig, KopoKopoConfig):
            keyring.register(model, [f"{n}_enc" for n in model.SECRETS])
