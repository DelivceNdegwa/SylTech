from django.apps import AppConfig


class SmsConfig(AppConfig):
    default_auto_field = "django.db.models.BigAutoField"
    name = "apps.sms"
    label = "sms"

    def ready(self) -> None:
        # The ISP's SMS credentials ({field: token}) are encrypted with the ISP's data key, so key rotation
        # must re-encrypt them like payment keys (apps.security.services.rotate_owner).
        from apps.security import keyring

        from .models import IspSms

        keyring.register(IspSms, ["secrets"])
