from django.conf import settings
from django.db import models
from django.db.models import Q

from apps.core.models import TimeStampedModel


class Faq(TimeStampedModel):
    """A question on the public site. Edited by platform admins."""

    class Audience(models.TextChoices):
        ISP = "isp", "ISPs"
        CUSTOMER = "customer", "Internet customers"
        BOTH = "both", "Everyone"

    question = models.CharField(max_length=200)
    answer = models.TextField(help_text="Plain text or simple Markdown.")
    audience = models.CharField(max_length=8, choices=Audience.choices, default=Audience.ISP)
    position = models.PositiveIntegerField(default=0)
    is_published = models.BooleanField(default=True)

    class Meta:
        ordering = ["position", "id"]

    def __str__(self) -> str:
        return self.question


class Post(TimeStampedModel):
    """A guide on the public site: router setups, gotchas, how-tos. Markdown body."""

    class Category(models.TextChoices):
        SETUP = "setup", "Setup guide"
        GOTCHA = "gotcha", "Gotcha"
        HOWTO = "howto", "How-to"
        NEWS = "news", "News"

    slug = models.SlugField(max_length=120, unique=True)
    title = models.CharField(max_length=160)
    summary = models.CharField(max_length=300)
    body = models.TextField(help_text="Markdown: headings, lists, **bold**, `code`, ``` code blocks ```, [links](https://…).")
    category = models.CharField(max_length=8, choices=Category.choices, default=Category.SETUP)
    tags = models.CharField(max_length=200, blank=True, help_text="Comma separated, e.g. winbox, hotspot")
    is_published = models.BooleanField(default=False)
    published_at = models.DateTimeField(null=True, blank=True)
    author = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                               related_name="+")
    reading_minutes = models.PositiveSmallIntegerField(default=1)

    class Meta:
        ordering = ["-published_at", "-created_at"]
        indexes = [models.Index(fields=["-published_at"], name="post_published_idx",
                                condition=Q(is_published=True))]

    def __str__(self) -> str:
        return self.title


class Directory(models.Model):
    """How the public "find your provider" search behaves (a single row, edited in Platform → Site content)."""

    id = models.PositiveSmallIntegerField(primary_key=True, default=1, editable=False)
    show_unhealthy = models.BooleanField(
        default=False, help_text="List ISPs whose routers are all down right now (they can't sell until one is back).")
    list_without_payments = models.BooleanField(
        default=False, help_text="List ISPs on the public map before they've connected M-Pesa (customers see them but "
                                 "pay at the venue or with vouchers).")
    open_signup = models.BooleanField(
        default=True,
        help_text="Anyone can create an ISP account. Off: sign-up is by invitation (Platform → ISPs → Add).")
    trial_minutes = models.PositiveIntegerField(
        default=5 * 24 * 60,
        help_text="Free trial for new ISPs, in minutes (default 5 days). Unpaid ISPs are locked out when it ends. "
                  "0 = no trial (never locked).")
    updated_at = models.DateTimeField(auto_now=True)

    def __str__(self) -> str:
        return "provider search"

    @classmethod
    def get(cls) -> "Directory":
        return cls.objects.get_or_create(pk=1)[0]



class LegalPage(models.Model):
    """The privacy notice and terms of use, written by the client (Platform → Site content → Legal pages).
    Hidden until published; every save keeps who changed it and when."""

    class Kind(models.TextChoices):
        PRIVACY = "privacy", "Privacy notice"
        TERMS = "terms", "Terms of use"

    kind = models.CharField(max_length=8, choices=Kind.choices, primary_key=True)
    title = models.CharField(max_length=120)
    body = models.TextField(blank=True, help_text="Markdown.")
    is_published = models.BooleanField(default=False)
    version = models.PositiveIntegerField(default=1, help_text="Goes up with every published change.")
    updated_at = models.DateTimeField(auto_now=True)
    updated_by = models.ForeignKey(settings.AUTH_USER_MODEL, null=True, blank=True, on_delete=models.SET_NULL,
                                   related_name="+")

    def __str__(self) -> str:
        return self.title
