from celery import shared_task

from . import services


@shared_task(name="apps.tenancy.lock_ended_trials")
def lock_ended_trials():
    services.warn_trials_ending()
    return services.lock_ended_trials()
