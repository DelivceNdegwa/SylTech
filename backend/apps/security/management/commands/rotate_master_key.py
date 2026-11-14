from django.core.management.base import BaseCommand

from apps.core import crypto
from apps.routers.models import Router
from apps.security import services


class Command(BaseCommand):
    help = ("Re-wrap every data key (and router secrets) under the first key in FIELD_ENCRYPTION_KEY. "
            "Put the new master key first, run this, then remove the old key.")

    def handle(self, *args, **opts):
        n = services.rewrap_all_keys()
        r = 0
        for router in Router.objects.only("id", "api_password_enc", "wg_private_key_enc"):
            api_pw, wg = router.api_password_enc, router.wg_private_key_enc
            Router.objects.filter(pk=router.pk).update(
                api_password_enc=crypto.rewrap(api_pw) if api_pw else "",
                wg_private_key_enc=crypto.rewrap(wg) if wg else "")
            r += 1
        self.stdout.write(self.style.SUCCESS(f"Re-wrapped {n} data keys and {r} routers' secrets."))
