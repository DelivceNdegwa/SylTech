from django.contrib import admin
from django.contrib.auth.admin import UserAdmin as BaseUserAdmin

from apps.core.admin_tools import FastAdmin

from .models import User


@admin.register(User)
class UserAdmin(FastAdmin, BaseUserAdmin):
    ordering = ("-date_joined",)
    list_display = ("email", "full_name", "phone", "is_platform_admin", "is_active", "date_joined")
    list_filter = ("is_platform_admin", "is_staff", "is_active")
    search_fields = ("email", "full_name", "phone")
    fieldsets = (
        (None, {"fields": ("email", "password")}),
        ("Profile", {"fields": ("full_name", "phone", "email_verified_at")}),
        ("Access", {"fields": ("is_active", "is_staff", "is_superuser", "is_platform_admin", "platform_role",
                               "groups", "user_permissions")}),
        ("Dates", {"fields": ("last_login", "date_joined")}),
    )
    add_fieldsets = (
        (None, {"classes": ("wide",),
                "fields": ("email", "full_name", "password1", "password2")}),
    )

    # Nobody changes their own role or access, superusers included: someone else has to.
    SELF_LOCKED = ("is_active", "is_staff", "is_superuser", "is_platform_admin", "platform_role", "groups",
                   "user_permissions")

    def get_readonly_fields(self, request, obj=None):
        base = tuple(super().get_readonly_fields(request, obj))
        return base + self.SELF_LOCKED if obj is not None and obj.pk == request.user.pk else base
