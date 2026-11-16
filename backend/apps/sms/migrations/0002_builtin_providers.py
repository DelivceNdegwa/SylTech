"""Built-in provider templates, as drafts: a platform admin tests each with real credentials and verifies it
before ISPs can choose it (same rule as any provider added later)."""

from django.db import migrations

BUILTIN = [
    {
        "name": "Africa's Talking", "website": "https://africastalking.com",
        "method": "POST", "url": "https://api.africastalking.com/version1/messaging", "body_format": "form",
        "headers": {"apiKey": "{{secret.api_key}}"},
        "params": {"username": "{{secret.username}}", "to": "{{to}}", "message": "{{message}}", "from": "{{sender}}"},
        "secret_fields": [{"key": "username", "label": "Username"}, {"key": "api_key", "label": "API key"}],
        "sender_label": "Sender ID or short code", "phone_format": "+254",
        "success_path": "SMSMessageData.Recipients.0.status", "success_values": ["Success"],
        "message_id_path": "SMSMessageData.Recipients.0.messageId", "error_path": "SMSMessageData.Message",
        "notes": "Live API. For their sandbox use https://api.sandbox.africastalking.com/version1/messaging "
                 "with the username 'sandbox' (as a separate provider).",
    },
    {
        "name": "Celcom Africa", "website": "https://celcomafrica.com",
        "method": "POST", "url": "https://isms.celcomafrica.com/api/services/sendsms/", "body_format": "json",
        "headers": {},
        "params": {"apikey": "{{secret.api_key}}", "partnerID": "{{secret.partner_id}}", "message": "{{message}}",
                   "shortcode": "{{sender}}", "mobile": "{{to}}"},
        "secret_fields": [{"key": "api_key", "label": "API key"}, {"key": "partner_id", "label": "Partner ID"}],
        "sender_label": "Sender ID (shortcode)", "phone_format": "254",
        "success_path": "responses.0.respose-code", "success_values": ["200"],
        "message_id_path": "responses.0.messageid", "error_path": "responses.0.response-description",
        "notes": "Their response really spells it 'respose-code'.",
    },
]


def add(apps, schema_editor):
    Provider = apps.get_model("sms", "Provider")
    for p in BUILTIN:
        Provider.objects.get_or_create(name=p["name"], defaults={**p, "builtin": True, "status": "draft"})


def remove(apps, schema_editor):
    apps.get_model("sms", "Provider").objects.filter(builtin=True, name__in=[p["name"] for p in BUILTIN]).delete()


class Migration(migrations.Migration):
    dependencies = [("sms", "0001_initial")]
    operations = [migrations.RunPython(add, remove)]
