"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { Check, ChevronDown, Copy, LifeBuoy } from "lucide-react";

import { Button, cx } from "@/components/ui";
import { api } from "@/lib/api";

export const ROUTER_GUIDE = "/guides/router-wont-connect-to-syltech";

const CHECKS: { title: string; body: React.ReactNode }[] = [
  { title: "Does the router itself have internet?",
    body: <>In its terminal run <code className="font-mono text-ink">/ping 8.8.8.8 count=3</code>. &ldquo;no route to host&rdquo; means it isn&rsquo;t online: plug your internet cable (from your provider&rsquo;s box or upstream router) into <span className="text-ink">ether1</span>, then run <code className="font-mono text-ink">/ip dhcp-client add interface=ether1 disabled=no</code> and ping again. A router only reachable from your laptop over a cable isn&rsquo;t online.</> },
  { title: "Did the whole script run?",
    body: <>The last line it prints starts with &ldquo;Syltech:&rdquo;. If you see red errors, or nothing after the first lines, copy the script again and paste all of it. Pasting twice is safe.</> },
  { title: "Is it RouterOS 7 or newer?",
    body: <>Your router&rsquo;s version shows at the bottom of WinBox (e.g. &ldquo;7.17&rdquo;). RouterOS 6 needs a different setup; ask support below and we&rsquo;ll get you connected.</> },
  { title: "Does your network block it?",
    body: <>Syltech&rsquo;s tunnel uses outgoing UDP port 51820. Most connections allow it; some office, hotel or campus networks don&rsquo;t. If the checks above pass, ask your internet provider to allow outgoing UDP 51820, or ask us.</> },
];

/** Shown while a new router hasn't dialled in: the usual causes in order, a read-only check to paste, and support. */
export function NotConnecting({ routerId, routerName, startOpen }: { routerId: string; routerName: string; startOpen: boolean }) {
  const [open, setOpen] = useState(startOpen);
  const [check, setCheck] = useState("");
  const [copied, setCopied] = useState(false);
  useEffect(() => setOpen((o) => o || startOpen), [startOpen]);
  useEffect(() => {
    if (!open || check) return;
    void api<{ check: string }>(`/routers/${routerId}/setup-script`).then((d) => setCheck(d.check)).catch(() => {});
  }, [open, check, routerId]);

  return (
    <div className="mt-6 border-t border-line pt-4" data-tour="not-connecting">
      <button onClick={() => setOpen(!open)} aria-expanded={open} className="flex w-full items-center justify-between text-left text-sm font-medium text-ink">
        Not connecting?
        <ChevronDown size={16} className={cx("text-muted transition-transform", open && "rotate-180")} aria-hidden />
      </button>
      {open && (
        <div className="mt-3 flex flex-col gap-4">
          <ol className="flex flex-col gap-3">
            {CHECKS.map((c, i) => (
              <li key={c.title} className="flex gap-3 text-sm">
                <span className="mt-0.5 font-mono text-xs text-muted">{i + 1}</span>
                <span><span className="block text-ink">{c.title}</span><span className="mt-0.5 block text-ink-2">{c.body}</span></span>
              </li>
            ))}
          </ol>
          <div className="rounded-md border border-line-strong bg-page">
            <div className="flex items-center justify-between border-b border-line px-3 py-2">
              <span className="text-xs text-muted">Still stuck? Paste this check into the router&rsquo;s terminal. It only reads, it changes nothing.</span>
              <Button variant="secondary" className="h-8 shrink-0 px-3 text-sm" disabled={!check}
                onClick={() => { void navigator.clipboard.writeText(check).then(() => { setCopied(true); setTimeout(() => setCopied(false), 2000); }); }}>
                {copied ? <><Check size={14} /> Copied</> : <><Copy size={14} /> Copy check</>}
              </Button>
            </div>
            <pre className="max-h-32 overflow-auto px-3 py-2 font-mono text-[0.7rem] leading-relaxed text-ink-2 whitespace-pre-wrap">{check || "Loading…"}</pre>
          </div>
          <p className="flex flex-wrap items-center gap-x-4 gap-y-2 text-sm">
            <Link href={`/tickets/syltech?new=routers&router=${routerId}&name=${encodeURIComponent(routerName)}`}
              className="inline-flex items-center gap-1.5 text-ink underline underline-offset-2"><LifeBuoy size={15} aria-hidden /> Ask support (include what the check printed)</Link>
            <Link href={ROUTER_GUIDE} className="text-ink-2 underline underline-offset-2 hover:text-ink">Full guide</Link>
          </p>
        </div>
      )}
    </div>
  );
}
