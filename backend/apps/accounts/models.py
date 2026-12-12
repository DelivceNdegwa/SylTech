import uuid

from django.contrib.auth.models import AbstractBaseUser, BaseUserManager, PermissionsMixin
from django.db import models
from django.utils import timezone


class UserManager(BaseUserManager):
    use_in_migrations = True

    def create_user(self, email: str, password: str | None = None, **extra):
        if not email:
            raise ValueError("Email is required")
        user = self.model(email=self.normalize_email(email).lower(), **extra)
        user.set_password(password)
        user.save(using=self._db)
        return user

    def create_superuser(self, email: str, password: str | None = None, **extra):
        extra.setdefault("is_staff", True)
        extra.setdefault("is_superuser", True)
        extra.setdefault("is_platform_admin", True)
        extra.setdefault("platform_role", "super_admin")
        return self.create_user(email, password, **extra)


class User(AbstractBaseUser, PermissionsMixin):
    """A person who logs in: Syltech platform staff or an ISP's staff (via Membership)."""

    id = models.UUIDField(primary_key=True, default=uuid.uuid4, editable=False)
    email = models.EmailField(unique=True)
    full_name = models.CharField(max_length=150)
    phone = models.CharField(max_length=20, blank=True)
    is_active = models.BooleanField(default=True)
    is_staff = models.BooleanField(default=False)  # Django admin access
    is_platform_admin = models.BooleanField(default=False)  # Syltech staff (may use the platform console)
    platform_role = models.CharField(
        max_length=16, blank=True, default="",
        choices=[("super_admin", "Super admin"), ("network_admin", "Network admin"), ("tech", "Tech"),
                 ("support", "Customer support"), ("finance", "Finance")],
        help_text="What a Syltech staff member may see and change (see apps/accounts/roles.py).")
    email_verified_at = models.DateTimeField(null=True, blank=True)
    token_version = models.PositiveIntegerField(
        default=1, help_text="Increment to sign the user out everywhere.")
    date_joined = models.DateTimeField(default=timezone.now)
    # Guided tour progress: {"seen": iso-date, "done": [chapter ids]}. Small, written only by /auth/me/tour.
    tour = models.JSONField(default=dict, blank=True)

    objects = UserManager()

    USERNAME_FIELD = "email"
    REQUIRED_FIELDS = ["full_name"]

    def __str__(self) -> str:
        return self.email

    @property
    def is_root(self) -> bool:
        """Syltech's root account (settings.ROOT_ACCOUNTS): a hidden superuser that nobody can delete, switch off or
        demote. Only the account itself changes its password (or resets it by email, from its own mailbox)."""
        from django.conf import settings

        return self.email.lower() in settings.ROOT_ACCOUNTS



# The root account, wherever the change comes from (Django admin, a shell, a bulk delete): never deleted, and always an
# active superuser. Queryset .update() skips signals; nothing in Syltech updates users' access that way.
from django.db.models.signals import pre_delete, pre_save  # noqa: E402
from django.dispatch import receiver  # noqa: E402


@receiver(pre_delete, sender=User)
def _keep_root(sender, instance: User, **kwargs):
    if instance.is_root:
        raise PermissionError("The root account can't be deleted.")


@receiver(pre_save, sender=User)
def _root_stays_root(sender, instance: User, **kwargs):
    if instance.is_root and instance.pk and User.objects.filter(pk=instance.pk).exists():
        if not (instance.is_active and instance.is_superuser and instance.is_platform_admin):
            raise PermissionError("The root account stays an active superuser.")
