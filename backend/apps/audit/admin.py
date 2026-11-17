from django.contrib import admin

from apps.core.admin_tools import FastAdmin

from .models import AuditLog


@admin.register(AuditLog)
class AuditLogAdmin(FastAdmin):
    list_display = ("created_at", "action", "isp", "actor", "target_type", "target_id", "ip_address")
    list_filter = ("action",)
    search_fields = ("action", "target_id", "actor__email", "isp__name")
    list_select_related = ("isp", "actor")
    readonly_fields = [f.name for f in AuditLog._meta.fields]

    def has_add_permission(self, request):
        return False

    def has_change_permission(self, request, obj=None):
        return False
