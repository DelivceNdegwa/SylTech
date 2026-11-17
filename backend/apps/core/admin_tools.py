"""Django admin that stays fast on big tables, and registration of every model that has no admin of its own.

Why the stock admin times out on a table with ~1M rows, and what each setting here does about it:

* The change list runs ``SELECT COUNT(*)`` for the paginator, and a second unfiltered one for "x of y". On Postgres a
  count reads the whole table (or index). ``FastPaginator`` gives the real count a short time budget and falls back
  to Postgres's own estimate (``pg_class.reltuples``); ``show_full_result_count = False`` drops the second count.
* Sorting by an unindexed column (a model's ``Meta.ordering``, or a clicked header) sorts every row before returning
  50. Default ordering here is the primary key, which is indexed.
* Every foreign key in ``list_display`` is a query per row unless joined: ``list_select_related`` is filled in.
* A foreign key on the edit page renders a ``<select>`` with every row of the other table (all subscribers, ...).
  ``raw_id_fields`` makes each one an ID box with a lookup popup instead.
* ``list_filter`` on a foreign key lists every related row too; filters here are only booleans and choices.

Secrets (encrypted keys, callback tokens) never appear: they're excluded from forms and lists.
"""
from __future__ import annotations

from django.apps import apps
from django.contrib import admin
from django.core.paginator import Paginator
from django.db import OperationalError, connection, models, transaction
from django.utils.functional import cached_property

COUNT_BUDGET_MS = 1500
SECRET_NAMES = {"wrapped", "secrets", "c2b_token", "callback_token", "public_token"}
LIST_SKIP = (models.TextField, models.JSONField, models.BinaryField)
SEARCHABLE = {"name", "title", "email", "phone", "username", "slug", "code", "subject", "receipt", "mpesa_receipt",
              "account_reference", "mac", "mac_address", "to", "recipient", "action", "full_name", "site"}


def is_secret(field: models.Field) -> bool:
    return field.name.endswith("_enc") or field.name in SECRET_NAMES


class FastPaginator(Paginator):
    """Exact count when it's quick; Postgres's estimate when counting would take longer than the budget."""

    @cached_property
    def count(self) -> int:
        try:
            with transaction.atomic(), connection.cursor() as cur:
                cur.execute(f"SET LOCAL statement_timeout = {COUNT_BUDGET_MS}")
                return Paginator.count.func(self)
        except OperationalError:  # cancelled by the timeout
            with connection.cursor() as cur:
                cur.execute("SELECT reltuples::bigint FROM pg_class WHERE oid = %s::regclass",
                            [self.object_list.model._meta.db_table])
                row = cur.fetchone()
            return max(int(row[0]) if row else 0, 0)


class FastAdmin(admin.ModelAdmin):
    """Base for every admin in the project (see the module docstring)."""

    paginator = FastPaginator
    show_full_result_count = False
    list_per_page = 50

    def __init__(self, model, admin_site):
        super().__init__(model, admin_site)
        # Foreign keys as ID boxes, unless this admin chose its own widgets.
        if not self.raw_id_fields and not self.autocomplete_fields:
            own = set(self.filter_horizontal) | set(self.filter_vertical)
            self.raw_id_fields = tuple(f.name for f in self._relations() if f.name not in own)

    def get_ordering(self, request):
        return self.ordering or ("-pk",)

    def _relations(self):
        return [f for f in self.model._meta.get_fields()
                if (f.many_to_one or f.one_to_one or f.many_to_many) and f.concrete and not f.auto_created]

    def get_list_select_related(self, request):
        if self.list_select_related:
            return self.list_select_related
        shown = set(self.get_list_display(request))
        return tuple(f.name for f in self._relations() if (f.many_to_one or f.one_to_one) and f.name in shown)

    def get_exclude(self, request, obj=None):
        base = list(super().get_exclude(request, obj) or ())
        return base + [f.name for f in self.model._meta.fields if is_secret(f)]


def auto_admin(model: type[models.Model]) -> type[FastAdmin]:
    """A sensible admin for a model nobody wrote one for."""
    fields = [f for f in model._meta.fields if not is_secret(f)]
    listed = [f.name for f in fields if not isinstance(f, LIST_SKIP)][:8]
    if model._meta.pk.name not in listed:
        listed = [model._meta.pk.name, *listed][:8]
    filters = [f.name for f in fields
               if (isinstance(f, models.BooleanField) or (f.choices and not f.is_relation))][:5]
    search = [f.name for f in fields if f.name in SEARCHABLE and isinstance(f, models.CharField)]
    search += [f"{f.name}__name" for f in fields if f.many_to_one and f.related_model._meta.model_name == "isp"]
    readonly = [f.name for f in fields if not f.editable or getattr(f, "auto_now", False)
                or getattr(f, "auto_now_add", False)]
    return type(f"{model.__name__}Admin", (FastAdmin,), {
        "list_display": listed, "list_filter": filters, "search_fields": search, "readonly_fields": readonly,
    })


def register_everything() -> None:
    """Register every project model that has no admin yet (called once admin.py modules have loaded)."""
    for model in apps.get_models():
        if model.__module__.startswith("apps.") and not admin.site.is_registered(model):
            admin.site.register(model, auto_admin(model))
