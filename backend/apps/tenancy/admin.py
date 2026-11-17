from django.contrib import admin

from apps.core.admin_tools import FastAdmin

from .models import ISP, Membership, Tier


@admin.register(Tier)
class TierAdmin(FastAdmin):
    list_display = ("name", "code", "price_monthly", "max_routers", "max_subscribers", "max_staff",
                    "trial_days", "is_default_signup", "is_public", "is_active")
    list_editable = ("max_routers", "max_subscribers", "max_staff", "is_public", "is_active")
    prepopulated_fields = {"code": ("name",)}


class MembershipInline(admin.TabularInline):
    model = Membership
    extra = 0
    raw_id_fields = ("user",)


@admin.register(ISP)
class ISPAdmin(FastAdmin):
    list_display = ("name", "slug", "tier", "status", "owner", "phone", "tier_expires_at",
                    "created_at")
    list_filter = ("status", "tier")
    search_fields = ("name", "slug", "email", "phone", "owner__email")
    list_select_related = ("tier", "owner")
    raw_id_fields = ("owner",)
    inlines = [MembershipInline]
