"""Turning a provider template (data) into one HTTP request, and reading the answer.

Safety: templates are never executed. A template is a set of strings with {{placeholders}}; each
placeholder is replaced by a plain value, and only afterwards is the whole request encoded (JSON, form
or query string), so a value can't break out of its field. URLs are fixed (no placeholders), must be
https to a public address (no private, loopback, link-local or metadata hosts), redirects are not
followed, and time and response size are capped.
"""

import ipaddress
import json
import math
import re
import shlex
import socket
from dataclasses import dataclass
from urllib.parse import parse_qsl, urlencode, urlsplit

import httpx

TOKEN = re.compile(r"\{\{\s*([a-z_][a-z0-9_.]*)\s*\}\}")
BASE_NAMES = {"to", "message", "sender"}
TIMEOUT = httpx.Timeout(10.0, connect=5.0)
MAX_RESPONSE = 64 * 1024
HEADER_NAME = re.compile(r"^[A-Za-z0-9-]{1,60}$")
FIELD_KEY = re.compile(r"^[a-z][a-z0-9_]{0,30}$")

GSM7 = set("@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !\"#¤%&'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§"
           "¿abcdefghijklmnopqrstuvwxyzäöñüà")
GSM7_EXT = set("^{}\\[~]|€")


class TemplateError(ValueError):
    pass


class SendError(Exception):
    def __init__(self, message: str, retryable: bool = False):
        super().__init__(message)
        self.message, self.retryable = message, retryable


def units(text: str) -> int:
    """SMS parts this text costs: 160 GSM-7 characters (153 per part when split), or 70/67 with emoji etc."""
    if all(c in GSM7 or c in GSM7_EXT for c in text):
        n = sum(2 if c in GSM7_EXT else 1 for c in text)
        return 1 if n <= 160 else math.ceil(n / 153)
    n = len(text.encode("utf-16-le")) // 2
    return 1 if n <= 70 else math.ceil(n / 67)


def phone_for(provider_format: str, phone: str) -> str:
    """Our numbers are stored as 2547XXXXXXXX; providers want different shapes."""
    digits = re.sub(r"\D", "", phone)
    if digits.startswith("0"):
        digits = "254" + digits[1:]
    if provider_format == "+254":
        return "+" + digits
    if provider_format == "0":
        return "0" + digits[3:]
    return digits


# --- validation (when a platform admin saves a template) ------------------------------------------------


def _names(value) -> set[str]:
    if isinstance(value, dict):
        return set().union(*(_names(v) for v in value.values())) if value else set()
    if isinstance(value, list):
        return set().union(*(_names(v) for v in value)) if value else set()
    return set(TOKEN.findall(value)) if isinstance(value, str) else set()


def validate(p) -> None:
    """Raise TemplateError with a plain message if the template can't be used safely."""
    u = urlsplit(p.url)
    if u.scheme != "https" or not u.hostname:
        raise TemplateError("The address must start with https://")
    if TOKEN.search(p.url):
        raise TemplateError("Put values like {{to}} in the fields, not in the address.")
    _public_host(u.hostname, resolve=False)
    if p.method not in ("GET", "POST"):
        raise TemplateError("Use GET or POST.")
    if p.method == "GET" and p.body_format != "query":
        raise TemplateError("GET requests send their fields in the query string.")
    keys = []
    for f in p.secret_fields:
        if not isinstance(f, dict) or not FIELD_KEY.match(str(f.get("key", ""))) or not str(f.get("label", "")).strip():
            raise TemplateError("Each credential needs a key (lowercase letters, digits, _) and a label.")
        keys.append(f["key"])
    if len(set(keys)) != len(keys):
        raise TemplateError("Two credentials have the same key.")
    for name, value in p.headers.items():
        if not HEADER_NAME.match(name) or not isinstance(value, str):
            raise TemplateError(f"Header {name!r} isn't valid.")
    if not isinstance(p.params, dict) or not p.params:
        raise TemplateError("Add the fields the provider expects (at least the number and the message).")
    used = _names(p.headers) | _names(p.params)
    allowed = BASE_NAMES | {f"secret.{k}" for k in keys}
    unknown = used - allowed
    if unknown:
        raise TemplateError(f"Unknown placeholder {{{{{sorted(unknown)[0]}}}}}. Use {{{{to}}}}, {{{{message}}}}, "
                            "{{sender}} or {{secret.<credential key>}}.")
    if not {"to", "message"} <= used:
        raise TemplateError("The fields must include {{to}} and {{message}}.")
    if p.success_path and not p.success_values:
        raise TemplateError("Say which values at that path mean success.")


# --- rendering and sending -------------------------------------------------------------------------------


def _fill(value, values: dict):
    if isinstance(value, dict):
        return {k: _fill(v, values) for k, v in value.items()}
    if isinstance(value, list):
        return [_fill(v, values) for v in value]
    if not isinstance(value, str):
        return value
    whole = TOKEN.fullmatch(value.strip())
    if whole:  # a field that is just one placeholder keeps the value as-is
        return values.get(whole.group(1), "")
    return TOKEN.sub(lambda m: str(values.get(m.group(1), "")), value)


@dataclass
class Request:
    method: str
    url: str
    headers: dict
    body: bytes | None
    query: dict | None

    def preview(self, secrets: dict) -> dict:
        """What would be sent, with credentials blanked: shown on test screens."""
        def hide(s: str) -> str:
            for v in secrets.values():
                if v and len(v) >= 3:
                    s = s.replace(v, "•" * 6)
            return s
        return {"method": self.method, "url": self.url + (("?" + urlencode(self.query)) if self.query else ""),
                "headers": {k: hide(v) for k, v in self.headers.items()},
                "body": hide(self.body.decode("utf-8", "replace")) if self.body else ""}


def build(p, *, secrets: dict, sender: str, to: str, message: str) -> Request:
    values = {"to": phone_for(p.phone_format, to), "message": message, "sender": sender,
              **{f"secret.{k}": v for k, v in secrets.items()}}
    headers = {k: str(_fill(v, values)) for k, v in p.headers.items()}
    if any("\r" in v or "\n" in v for v in headers.values()):
        raise SendError("A header value contains a line break.")
    fields = _fill(p.params, values)
    body, query = None, None
    if p.body_format == "json":
        body = json.dumps(fields).encode()
        headers.setdefault("Content-Type", "application/json")
    elif p.body_format == "form":
        body = urlencode({k: str(v) for k, v in fields.items()}).encode()
        headers.setdefault("Content-Type", "application/x-www-form-urlencoded")
    else:
        query = {k: str(v) for k, v in fields.items()}
    headers.setdefault("Accept", "application/json")
    return Request(p.method, p.url, headers, body, query)


def _public_host(host: str, resolve: bool = True) -> None:
    try:
        ips = [ipaddress.ip_address(host)]
    except ValueError:
        if host.lower() in ("localhost",) or host.lower().endswith((".local", ".internal", ".localhost")):
            raise TemplateError("That address isn't on the public internet.") from None
        if not resolve:
            return
        try:
            ips = {ipaddress.ip_address(a[4][0]) for a in socket.getaddrinfo(host, 443, proto=socket.IPPROTO_TCP)}
        except socket.gaierror as exc:
            raise SendError(f"Couldn't find {host}.", retryable=True) from exc
    for ip in ips:
        if not ip.is_global or ip.is_multicast:
            raise TemplateError("That address isn't on the public internet.")


def dig(data, path: str):
    """Value at a dotted path like responses.0.respose-code (numbers index lists)."""
    cur = data
    for part in [x for x in path.split(".") if x]:
        if isinstance(cur, list) and part.isdigit() and int(part) < len(cur):
            cur = cur[int(part)]
        elif isinstance(cur, dict) and part in cur:
            cur = cur[part]
        else:
            return None
    return cur


@dataclass
class Result:
    ok: bool
    status: int
    message_id: str
    error: str
    response: str


def send(req: Request, p, client: httpx.Client | None = None) -> Result:
    _public_host(urlsplit(req.url).hostname or "")
    own = client is None
    client = client or httpx.Client(timeout=TIMEOUT, follow_redirects=False)
    try:
        with client.stream(req.method, req.url, headers=req.headers, content=req.body, params=req.query) as r:
            raw = b""
            for chunk in r.iter_bytes():
                raw += chunk
                if len(raw) > MAX_RESPONSE:
                    break
            status = r.status_code
    except httpx.TimeoutException as exc:
        raise SendError("The provider didn't answer in time.", retryable=True) from exc
    except httpx.HTTPError as exc:
        raise SendError(f"Couldn't reach the provider ({type(exc).__name__}).", retryable=True) from exc
    finally:
        if own:
            client.close()
    text = raw[:MAX_RESPONSE].decode("utf-8", "replace")
    try:
        data = json.loads(text)
    except ValueError:
        data = None
    if p.success_path:
        got = dig(data, p.success_path) if data is not None else None
        ok = 200 <= status < 300 and got is not None and str(got) in [str(v) for v in p.success_values]
    else:
        ok = 200 <= status < 300
    mid = str(dig(data, p.message_id_path) or "")[:80] if (p.message_id_path and data is not None) else ""
    err = ""
    if not ok:
        detail = dig(data, p.error_path) if (p.error_path and data is not None) else None
        err = str(detail or f"The provider answered {status}: {text[:140]}")[:255]
    return Result(ok, status, mid, err, text[:2000])


# --- importing a curl command ----------------------------------------------------------------------------


def parse_curl(command: str) -> dict:
    """Read a provider's example curl command into template fields. Values stay as written; the admin then
    swaps the real ones for {{to}}, {{message}}, {{sender}} and {{secret.<key>}}."""
    try:
        parts = shlex.split(command.replace("\\\n", " "))
    except ValueError as exc:
        raise TemplateError(f"Couldn't read that command: {exc}.") from exc
    if not parts or parts[0] != "curl":
        raise TemplateError("Paste a command that starts with curl.")
    method, url, headers, data, is_json, force_get = None, "", {}, [], False, False
    i = 1
    while i < len(parts):
        a = parts[i]
        nxt = parts[i + 1] if i + 1 < len(parts) else ""
        if a in ("-X", "--request"):
            method, i = nxt.upper(), i + 2
        elif a in ("-H", "--header"):
            k, _, v = nxt.partition(":")
            headers[k.strip()] = v.strip()
            i += 2
        elif a in ("-d", "--data", "--data-raw", "--data-binary", "--data-urlencode"):
            data.append(nxt)
            i += 2
        elif a == "--json":
            data.append(nxt)
            is_json = True
            i += 2
        elif a in ("-G", "--get"):
            force_get, i = True, i + 1
        elif a in ("--url",):
            url, i = nxt, i + 2
        elif a.startswith("-"):
            i += 2 if a in ("-u", "--user", "-o", "--output", "-A", "--user-agent", "-e", "--referer") else 1
        else:
            url, i = a, i + 1
    if not url:
        raise TemplateError("No address found in that command.")
    split = urlsplit(url)
    params: dict = dict(parse_qsl(split.query, keep_blank_values=True))
    base = split._replace(query="").geturl()
    ctype = next((v for k, v in headers.items() if k.lower() == "content-type"), "")
    body_format = "query" if force_get or (not data and (method in (None, "GET"))) else "form"
    if data:
        joined = "&".join(data)
        if is_json or "json" in ctype or joined.strip().startswith("{"):
            try:
                params.update(json.loads(joined))
            except ValueError as exc:
                raise TemplateError("The JSON body in that command isn't valid JSON.") from exc
            body_format = "json"
        else:
            params.update(dict(parse_qsl(joined, keep_blank_values=True)))
    headers = {k: v for k, v in headers.items() if k.lower() not in ("content-type", "accept", "content-length")}
    return {"method": "GET" if body_format == "query" else (method or "POST"), "url": base, "headers": headers,
            "params": params, "body_format": body_format}
