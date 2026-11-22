"use client";

import { useState } from "react";
import { Check, Copy, Download, Printer } from "lucide-react";

import { Button, SectionIntro } from "@/components/ui";
import { useSession } from "@/lib/session";

type Target = "packages" | "wifi";
const QR = (t: Target, fmt: "svg" | "png" = "svg", download = false) =>
  `/api/v1/isp/qr?target=${t}&fmt=${fmt}${download ? "&download=true" : ""}`;

/** QR codes an ISP prints or shares: one opens their packages page, one joins their Wi-Fi. */
export default function QrCodesPage() {
  const { isp } = useSession();
  if (!isp) return null;
  const wifi = isp.wifi_name || isp.name;
  const link = `${typeof window === "undefined" ? "" : window.location.origin}/portal/${isp.slug}?from=qr`;
  return (
    <div className="flex flex-col gap-4">
      <SectionIntro title="QR codes" body="Put these on posters, receipts, WhatsApp status or your shop counter. Customers scan with their phone camera; no app needed." />
      <div className="grid gap-4 md:grid-cols-2">
        <QrCard target="packages" title="Buy a package" link={link} ispName={isp.name}
          body="Opens your packages page. Customers pick one and pay as usual. Works anywhere to look and choose; to get online they connect to your Wi-Fi when asked."
          poster={{ heading: "Get online", line: `Scan to choose a ${isp.name} package`, foot: `Then connect to the Wi-Fi “${wifi}”` }} />
        <QrCard target="wifi" title={`Join “${wifi}”`} ispName={isp.name}
          body="Connects the phone to your Wi-Fi by itself; the sign-in page with your packages then pops up. Best placed where your signal is."
          poster={{ heading: "Free to join", line: `Scan to connect to “${wifi}”`, foot: "Then choose a package on the page that opens" }} />
      </div>
      <p className="text-sm text-muted">Changed your Wi-Fi name? Print the Wi-Fi code again: it carries the name.</p>
    </div>
  );
}

function QrCard({ target, title, body, link, ispName, poster }: {
  target: Target; title: string; body: string; link?: string; ispName: string;
  poster: { heading: string; line: string; foot: string };
}) {
  const [copied, setCopied] = useState(false);

  async function print() {
    const svg = await fetch(QR(target), { credentials: "same-origin" }).then((r) => r.text()).catch(() => "");
    const w = window.open("", "_blank", "width=720,height=960");
    if (!w || !svg) return;
    const esc = (s: string) => s.replace(/[&<>"]/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;" })[c]!);
    w.document.write(`<!doctype html><html><head><meta charset="utf-8"><title>${esc(ispName)}</title><style>
      @page{size:A5;margin:12mm} body{font-family:system-ui,sans-serif;text-align:center;color:#111;margin:0;padding:24px}
      h1{font-size:44px;margin:8px 0 4px} p{font-size:20px;margin:6px 0} .qr svg{width:80%;max-width:420px;height:auto}
      .isp{font-size:16px;color:#555;margin-top:24px}</style></head><body>
      <h1>${esc(poster.heading)}</h1><p>${esc(poster.line)}</p><div class="qr">${svg}</div><p>${esc(poster.foot)}</p>
      <p class="isp">${esc(ispName)}</p><script>window.onload=()=>{window.print()}</script></body></html>`);
    w.document.close();
  }

  return (
    <section data-tour={`qr-${target}`} className="panel flex flex-col gap-4 px-5 py-5">
      <div>
        <h2 className="font-medium text-ink">{title}</h2>
        <p className="mt-1 text-sm text-ink-2">{body}</p>
      </div>
      {/* eslint-disable-next-line @next/next/no-img-element -- an SVG generated per ISP by the API */}
      <img src={QR(target)} alt={`QR code: ${title}`} width={220} height={220} className="mx-auto size-56 rounded-lg bg-white p-1" />
      {link && (
        <div className="flex items-center gap-2 rounded-lg border border-line bg-page px-3 py-2">
          <code className="min-w-0 flex-1 truncate text-xs text-ink-2">{link}</code>
          <button type="button" aria-label="Copy link" onClick={() => navigator.clipboard?.writeText(link).then(() => { setCopied(true); setTimeout(() => setCopied(false), 1500); }).catch(() => {})}
            className="text-ink-2 hover:text-ink">{copied ? <Check size={15} className="text-led-green" /> : <Copy size={15} />}</button>
        </div>
      )}
      <div className="flex flex-wrap gap-2">
        <Button variant="secondary" className="h-9" onClick={print}><Printer size={15} /> Print a poster</Button>
        <a href={QR(target, "png", true)} className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-line-strong px-3.5 text-sm text-ink hover:border-ink/50"><Download size={15} /> PNG</a>
        <a href={QR(target, "svg", true)} className="inline-flex h-9 items-center gap-1.5 rounded-lg border border-line-strong px-3.5 text-sm text-ink hover:border-ink/50"><Download size={15} /> SVG</a>
      </div>
    </section>
  );
}
