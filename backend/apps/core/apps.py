from django.apps import AppConfig


class CoreConfig(AppConfig):
    default_auto_field = "django.db.models.BigAutoField"
    name = "apps.core"

    def ready(self):
        # Runs after django.contrib.admin has imported every admin.py: give the remaining models an admin.
        from .admin_tools import register_everything
        register_everything()
