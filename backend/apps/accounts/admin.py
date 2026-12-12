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
        if obj is not None and obj.is_root:  # the root account: nobody demotes or switches it off, not even itself
            return base + self.SELF_LOCKED + ("email",)
        return base + self.SELF_LOCKED if obj is not None and obj.pk == request.user.pk else base

    def has_delete_permission(self, request, obj=None):
        if obj is not None and obj.is_root:
            return False
        return super().has_delete_permission(request, obj)

    def delete_queryset(self, request, queryset):  # bulk delete from the list: the root account is never in it
        super().delete_queryset(request, queryset.exclude(email__in=_root_emails()))

    def user_change_password(self, request, id, form_url=""):
        from django.core.exceptions import PermissionDenied

        obj = self.get_object(request, id)
        if obj is not None and obj.is_root and obj.pk != request.user.pk:
            raise PermissionDenied("Only the root account itself can change its password.")
        return super().user_change_password(request, id, form_url)


def _root_emails():
    from django.conf import settings

    return list(settings.ROOT_ACCOUNTS)
