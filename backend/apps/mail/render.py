"""One simple, calm layout for every email: the message, an optional button, and who it's from. Plain text
alongside (some phones and filters prefer it). No images, no tracking."""

from html import escape


def html(*, title: str, lines: list[str], button: tuple[str, str] | None = None, footer: str = "") -> str:
    paras = "".join(f'<p style="margin:0 0 14px;line-height:1.55">{escape(line)}</p>' for line in lines if line)
    cta = ""
    if button:
        label, url = button
        cta = (f'<p style="margin:22px 0"><a href="{escape(url, quote=True)}" style="background:#1f2330;color:#f4f1ea;'
               f'padding:11px 18px;border-radius:8px;text-decoration:none;font-weight:600;display:inline-block">'
               f"{escape(label)}</a></p>"
               f'<p style="margin:0 0 14px;font-size:12px;color:#6b6f7b;word-break:break-all">{escape(url)}</p>')
    foot = f'<p style="margin:26px 0 0;font-size:12px;color:#8a8d96">{escape(footer)}</p>' if footer else ""
    return (
        '<!doctype html><html><body style="margin:0;background:#f3f1ec;padding:24px 12px;'
        'font-family:-apple-system,Segoe UI,Roboto,Helvetica,Arial,sans-serif;color:#1f2330">'
        '<div style="max-width:520px;margin:0 auto;background:#ffffff;border:1px solid #e4e0d6;border-radius:12px;'
        'padding:28px 26px">'
        '<p style="margin:0 0 18px;font-size:13px;letter-spacing:.02em;color:#6b6f7b">Syltech Telecom</p>'
        f'<h1 style="margin:0 0 16px;font-size:20px;line-height:1.3">{escape(title)}</h1>'
        f"{paras}{cta}{foot}</div></body></html>"
    )


def text(*, title: str, lines: list[str], button: tuple[str, str] | None = None, footer: str = "") -> str:
    out = [title, "", *[line for line in lines if line]]
    if button:
        out += ["", f"{button[0]}: {button[1]}"]
    if footer:
        out += ["", footer]
    return "\n".join(out)
