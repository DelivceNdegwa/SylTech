from celery import shared_task

from . import services


@shared_task(name="apps.billing.roll_invoices")
def roll_invoices():
    return services.roll()
