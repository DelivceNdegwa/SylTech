from django.apps import AppConfig


class PaymentsConfig(AppConfig):
    default_auto_field = "django.db.models.BigAutoField"
    name = "apps.payments"

    def ready(self) -> None:
        from apps.security import keyring

        from .models import MpesaConfig

        keyring.register(MpesaConfig, ["consumer_key_enc", "consumer_secret_enc", "passkey_enc"])
