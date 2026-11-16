"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ChevronLeft, ChevronRight, Phone, Search } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { Ranked, Tile } from "@/components/bars";
import { Button, cx, Led, Segmented, Spinner } from "@/components/ui";
import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { phoneLocal, relative } from "@/lib/subscribers";

/** Names that are really phone numbers read better the Kenyan way: 0712 345 678. */
const nice = (n: string) => (/^254\d{9}$/.test(n) ? phoneLocal(n) : n);

type Kind = "all" | "pppoe" | "hotspot";
type Summary = {
  at: string; routers_reporting: number; routers: number; online: number; online_pppoe: number; online_hotspot: number;
  not_in_syltech: number; paying: number; health: number | null; unhealthy: number; anomalies: number;
  makers: { name: string; n: number }[]; signal: { good: number; fair: number; weak: number };
  by_site: { name: string; online: number; problems: number }[];
};
export type Issue = {
  id: number; kind: string; anomaly: boolean; text: string; started_at: string; ended_at: string | null; subscriber_id: string;
  customer: string; customer_kind: "pppoe" | "hotspot"; phone: string; router: string;
};
type Row = {
  kind: "pppoe" | "hotspot"; login: string; mac: string; ip: string; uptime: number; signal: number | null; ap: string;
  down_bps: number; cap_bps: number; plan_kbps: number | null; device: string; maker: string; private_mac: boolean;
  sub: string | null; name: string; package: string; issues: string[]; router: string; site: string;
};

const KIND_LABEL = { pppoe: "Home", hotspot: "Hotspot" } as const;

export function since(s: number) {
  if (s < 3600) return `${Math.max(1, Math.round(s / 60))} min`;
  if (s < 86400) return `${Math.floor(s / 3600)} h ${Math.round((s % 3600) / 60)} min`;
  return `${Math.floor(s / 86400)} d ${Math.floor((s % 86400) / 3600)} h`;
}
const mbps = (bps: number) => (bps >= 1e6 ? `${(bps / 1e6).toFixed(1)} Mbps` : `${Math.round(bps / 1e3)} kbps`);
const signalTone = (s: number | null) => (s == null ? "off" : s >= -65 ? "green" : s >= -75 ? "amber" : "red");

/** Service availability → Customers: how your customers' connections are doing right now. */
export function CustomerHealth() {
  const [kind, setKind] = useState<Kind>("all");
  const [site, setSite] = useState("");
  const qs = `kind=${kind}${site ? `&site=${encodeURIComponent(site)}` : ""}`;
  const { data: s } = usePoll(() => api<Summary>(`/analytics/live?${qs}`), 30_000, [qs], `live:${qs}`);

  if (s && s.routers === 0) {
    return (
      <section className="panel px-6 py-10 text-center">
        <h2 className="font-medium text-ink">Nothing to show yet</h2>
        <p className="mx-auto mt-1 max-w-md text-sm text-ink-2">Syltech reads who&rsquo;s online from each router every minute, once a router is connected and online.</p>
      </section>
    );
  }
  const healthTone = s?.health == null ? undefined : s.health >= 95 ? "green" : s.health >= 85 ? "amber" : "red";
  const sig = s ? s.signal.good + s.signal.fair + s.signal.weak : 0;
  return (
    <div className="flex flex-col gap-5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <Segmented label="Customers" value={kind} onChange={setKind}
          options={[{ value: "all", label: "Everyone" }, { value: "pppoe", label: "Home (PPPoE)" }, { value: "hotspot", label: "Hotspot" }]} />
        <div className="flex items-center gap-3">
          {s && <span className="text-xs text-muted">Live · updated every minute{s.routers_reporting < s.routers ? ` · ${s.routers - s.routers_reporting} router${s.routers - s.routers_reporting === 1 ? "" : "s"} not reporting` : ""}</span>}
          {s && s.by_site.length > 1 && (
            <select value={site} onChange={(e) => setSite(e.target.value)} aria-label="Filter by area"
              className="h-9 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
              <option value="">All areas</option>
              {s.by_site.map((a) => <option key={a.name} value={a.name}>{a.name}</option>)}
            </select>
          )}
        </div>
      </div>

      <section data-tour="health-summary" className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" aria-label="Summary">
        <Tile label="Online now" value={s ? String(s.online) : "…"}
          hint={s ? `${s.online_pppoe} home · ${s.online_hotspot} hotspot${s.not_in_syltech ? ` · ${s.not_in_syltech} not in Syltech` : ""}` : " "} />
        <Tile label="Healthy" value={s?.health == null ? "—" : `${s.health}%`} tone={healthTone}
          hint={s ? `Of ${s.paying} paying customer${s.paying === 1 ? "" : "s"}` : " "} />
        <Tile label="Need attention" value={s ? String(s.unhealthy) : "…"} tone={s?.unhealthy ? "red" : undefined}
          hint="Weak Wi-Fi, reconnecting, or paid but not connected" />
        <Tile label="Set up wrong" value={s ? String(s.anomalies) : "…"} tone={s?.anomalies ? "amber" : undefined}
          hint="No speed limit, more than their plan, online after expiry" />
      </section>

      <div className="grid gap-1.5 xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        <div className="flex flex-col gap-1.5">
          <IssueList title="Needs attention" hint="Call before they call you. Each one says what's wrong in plain words." group="unhealthy" kind={kind} site={site}
            empty="Nobody is having a bad time right now." />
          <IssueList title="Set up wrong" hint="Usually costs you money: fix the package or the router, then it clears by itself." group="anomalies" kind={kind} site={site}
            empty="Nothing set up wrong." />
        </div>
        <div className="flex flex-col gap-1.5">
          <section className="panel px-5 py-4">
            <h2 className="font-medium">Wi-Fi signal</h2>
            <p className="text-xs text-muted">Devices connected straight to your Wi-Fi.</p>
            {sig ? (
              <>
                <div className="mt-3 flex h-2.5 overflow-hidden rounded-full bg-line" role="img"
                  aria-label={`${s!.signal.good} good, ${s!.signal.fair} fair, ${s!.signal.weak} weak`}>
                  <span className="bg-led-green" style={{ width: `${(s!.signal.good / sig) * 100}%` }} />
                  <span className="bg-led-amber" style={{ width: `${(s!.signal.fair / sig) * 100}%` }} />
                  <span className="bg-led-red" style={{ width: `${(s!.signal.weak / sig) * 100}%` }} />
                </div>
                <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-ink-2">
                  <Led color="green">{s!.signal.good} good</Led><Led color="amber">{s!.signal.fair} fair</Led><Led color="red">{s!.signal.weak} weak</Led>
                </div>
              </>
            ) : <p className="py-3 text-sm text-muted">No Wi-Fi readings yet.</p>}
          </section>
          <section className="panel px-5 py-4">
            <h2 className="font-medium">Devices</h2>
            <p className="text-xs text-muted">From the name each device gives itself. Many phones hide their maker.</p>
            <div className="mt-3"><Ranked empty="No devices named yet." rows={(s?.makers ?? []).map((m) => ({ name: m.name, value: m.n, text: String(m.n) }))} /></div>
          </section>
          <section className="panel px-5 py-4">
            <h2 className="font-medium">By area</h2>
            <p className="text-xs text-muted">Online now, and how many have a problem.</p>
            <div className="mt-3"><Ranked empty="No one online." rows={(s?.by_site ?? []).map((a) => ({ name: a.name, value: a.online,
              text: `${a.online}${a.problems ? ` · ${a.problems} with a problem` : ""}`, tone: a.problems ? "amber" : "ink" }))} /></div>
          </section>
        </div>
      </div>

      <OnlineNow kind={kind} site={site} />
    </div>
  );
}

function IssueList({ title, hint, group, kind, site, empty }: { title: string; hint: string; group: "unhealthy" | "anomalies"; kind: Kind; site: string; empty: string }) {
  const base = `/analytics/live/issues?group=${group}&kind=${kind}${site ? `&site=${encodeURIComponent(site)}` : ""}&limit=8`;
  const [items, setItems] = useState<Issue[] | null>(null);
  const [next, setNext] = useState<number | null>(null);
  const [busy, setBusy] = useState(false);
  const { data } = usePoll(() => api<{ items: Issue[]; next: number | null }>(base), 60_000, [base], `issues:${base}`);
  useEffect(() => { if (data) { setItems(data.items); setNext(data.next); } }, [data]);
  async function more() {
    if (!next) return;
    setBusy(true);
    try { const p = await api<{ items: Issue[]; next: number | null }>(`${base}&before=${next}`); setItems((x) => [...(x ?? []), ...p.items]); setNext(p.next); }
    finally { setBusy(false); }
  }
  return (
    <section className="panel px-5 py-4" data-tour={group === "unhealthy" ? "attention" : undefined}>
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="font-medium">{title}</h2>
          <p className="text-xs text-muted">{hint}</p>
        </div>
        {group === "unhealthy" && <DownloadCsv table="customer-issues" label="Download all problems" />}
      </div>
      {!items ? <div className="mt-3 h-16 animate-pulse rounded bg-surface-2" /> : items.length === 0 ? (
        <p className="py-4 text-sm text-muted">{empty}</p>
      ) : (
        <ul className="mt-2 divide-y divide-line">
          {items.map((i) => <IssueRow key={i.id} i={i} />)}
        </ul>
      )}
      {next && <Button variant="ghost" className="mt-2 h-8 px-2" loading={busy} onClick={more}>Show more</Button>}
    </section>
  );
}

export function IssueRow({ i, compact }: { i: Issue; compact?: boolean }) {
  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-1 py-2.5 text-sm">
      <span className={cx("size-2 shrink-0 rounded-full", i.anomaly ? "bg-led-amber" : "bg-led-red")} aria-hidden />
      <div className="min-w-0 flex-1">
        {!compact && (
          <Link href={`/subscribers/${i.subscriber_id}`} className="font-medium text-ink hover:underline">
            {nice(i.customer)} <span className="text-xs font-normal text-muted">· {i.customer_kind === "pppoe" ? "Home" : "Hotspot"}</span>
          </Link>
        )}
        <p className={compact ? "text-ink" : "text-ink-2"}>{i.text}</p>
      </div>
      <span className="text-xs text-muted">{i.ended_at ? `Cleared ${relative(i.ended_at)}` : `Since ${relative(i.started_at)}`}{i.router && !compact ? ` · ${i.router}` : ""}</span>
      {!compact && i.phone && (
        <a href={`tel:+${i.phone.replace(/^\+/, "")}`} className="inline-flex items-center gap-1.5 rounded-md border border-line-strong px-2.5 py-1 text-xs text-ink hover:border-ink-2" aria-label={`Call ${nice(i.customer)}`}>
          <Phone size={13} aria-hidden /> Call
        </a>
      )}
    </li>
  );
}

function OnlineNow({ kind, site }: { kind: Kind; site: string }) {
  const [q, setQ] = useState("");
  const [term, setTerm] = useState("");
  const [problems, setProblems] = useState(false);
  const [page, setPage] = useState(1);
  useEffect(() => { const t = setTimeout(() => { setTerm(q.trim()); setPage(1); }, 300); return () => clearTimeout(t); }, [q]);
  useEffect(() => setPage(1), [kind, site, problems]);
  const url = `/analytics/live/devices?kind=${kind}&page=${page}&page_size=25${site ? `&site=${encodeURIComponent(site)}` : ""}${term ? `&q=${encodeURIComponent(term)}` : ""}${problems ? "&problems=true" : ""}`;
  const { data } = usePoll(() => api<{ items: Row[]; total: number; page: number; page_size: number }>(url), 60_000, [url], `devices:${url}`);
  const pages = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;
  return (
    <section className="panel" aria-label="Online now">
      <div className="flex flex-wrap items-center gap-3 border-b border-line px-5 py-3">
        <h2 className="mr-auto font-medium">Online now {data && <span className="ml-1 font-mono text-xs text-muted">{data.total}</span>}</h2>
        <DownloadCsv table="online-now" params={{ kind: kind !== "all" && kind, site }} />
        <label className="flex items-center gap-2 text-sm text-ink-2">
          <input type="checkbox" className="size-4 accent-[var(--teal)]" checked={problems} onChange={(e) => setProblems(e.target.checked)} /> Only with a problem
        </label>
        <label className="relative w-full sm:w-64">
          <span className="sr-only">Search</span>
          <Search size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden />
          <input value={q} onChange={(e) => setQ(e.target.value)} placeholder="Name, device, IP or MAC"
            className="h-9 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none" />
        </label>
      </div>
      {!data ? <div className="p-5"><Spinner label="Loading" /></div> : data.items.length === 0 ? (
        <p className="px-5 py-8 text-center text-sm text-muted">{problems || term ? "Nobody matches." : "Nobody online right now."}</p>
      ) : (
        <>
          <ul className="divide-y divide-line sm:hidden">
            {data.items.map((r) => (
              <li key={`${r.kind}:${r.login}`} className="px-4 py-3 text-sm">
                <div className="flex items-center justify-between gap-2">
                  <Who r={r} />
                  {r.signal != null && <Led color={signalTone(r.signal)}>{r.signal} dBm</Led>}
                </div>
                <p className="mt-1 text-xs text-muted">{[r.maker || r.device || (r.private_mac ? "Private address" : ""), r.ip, `on for ${since(r.uptime)}`].filter(Boolean).join(" · ")}</p>
              </li>
            ))}
          </ul>
          <div className="hidden overflow-x-auto sm:block">
            <table className="w-full min-w-[900px] text-left text-sm">
              <thead className="text-xs text-muted">
                <tr className="border-b border-line">
                  <th className="px-5 py-2.5 font-normal">Customer</th>
                  <th className="px-3 py-2.5 font-normal">Device</th>
                  <th className="px-3 py-2.5 font-normal">Signal</th>
                  <th className="px-3 py-2.5 font-normal">Speed now</th>
                  <th className="px-3 py-2.5 font-normal">Online for</th>
                  <th className="px-3 py-2.5 font-normal">IP</th>
                  <th className="px-5 py-2.5 font-normal">Router</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-line">
                {data.items.map((r) => (
                  <tr key={`${r.kind}:${r.login}`}>
                    <td className="px-5 py-2.5"><Who r={r} /></td>
                    <td className="px-3 py-2.5 text-ink-2">
                      {r.maker || r.device || <span className="text-muted">{r.private_mac ? "Private address" : "Unknown"}</span>}
                      {r.device && r.maker && <span className="block text-xs text-muted">{r.device}</span>}
                    </td>
                    <td className="px-3 py-2.5">{r.signal != null ? <Led color={signalTone(r.signal)}><span className="font-mono tabular-nums text-ink">{r.signal} dBm</span></Led> : <span className="text-muted">Cable / CPE</span>}</td>
                    <td className="px-3 py-2.5 font-mono tabular-nums text-ink-2">
                      {r.cap_bps ? <>{mbps(r.down_bps)} <span className="text-xs text-muted">of {mbps(r.cap_bps)}</span></> : <span className="text-warn-ink">No limit</span>}
                    </td>
                    <td className="px-3 py-2.5 tabular-nums text-ink-2">{since(r.uptime)}</td>
                    <td className="px-3 py-2.5 font-mono text-xs text-ink-2">{r.ip}</td>
                    <td className="px-5 py-2.5 text-ink-2">{r.router}<span className="block text-xs text-muted">{r.site}</span></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
          {pages > 1 && (
            <nav className="flex items-center justify-between border-t border-line px-5 py-3 text-sm text-ink-2" aria-label="Pages">
              <span>Page {page} of {pages}</span>
              <span className="flex gap-1">
                <button className="rounded-md border border-line-strong p-2 disabled:opacity-40" disabled={page <= 1} onClick={() => setPage(page - 1)} aria-label="Previous page"><ChevronLeft size={15} /></button>
                <button className="rounded-md border border-line-strong p-2 disabled:opacity-40" disabled={page >= pages} onClick={() => setPage(page + 1)} aria-label="Next page"><ChevronRight size={15} /></button>
              </span>
            </nav>
          )}
        </>
      )}
    </section>
  );
}

function Who({ r }: { r: Row }) {
  const label = nice(r.name) || (r.kind === "pppoe" ? r.login : r.mac);
  return (
    <div className="min-w-0">
      <div className="flex items-center gap-2">
        {r.issues.length > 0 && <span className="size-2 shrink-0 rounded-full bg-led-red" title="Has a problem" aria-label="Has a problem" />}
        {r.sub ? <Link href={`/subscribers/${r.sub}`} className="truncate font-medium text-ink hover:underline">{label}</Link>
          : <span className="truncate text-ink">{label}</span>}
      </div>
      <span className="block text-xs text-muted">{KIND_LABEL[r.kind]}{r.package ? ` · ${r.package}` : ""}{!r.sub ? " · not in Syltech" : ""}</span>
    </div>
  );
}

/** On a subscriber's page: are they online right now, on what, and is anything wrong. */
export function SubscriberLive({ id }: { id: string }) {
  const { data } = usePoll(() => api<{ online: boolean; sessions: Row[]; last_seen_at: string | null; issues: Issue[] }>(`/analytics/live/subscriber/${id}`),
    60_000, [id], `sub-live:${id}`);
  if (!data) return null;
  const r = data.sessions[0];
  return (
    <section className="panel px-5 py-4" aria-label="Right now">
      <div className="flex items-center justify-between gap-2">
        <h2 className="font-medium">Right now</h2>
        <Led color={data.online ? "green" : "off"}>{data.online ? "Online" : "Offline"}</Led>
      </div>
      {r ? (
        <dl className="mt-3 grid grid-cols-[auto_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-sm">
          <dt className="text-muted">Device</dt>
          <dd className="truncate text-ink">{r.maker || r.device || (r.private_mac ? "Private address" : "Unknown")}{r.device && r.maker ? <span className="text-muted"> · {r.device}</span> : null}</dd>
          {r.signal != null && <><dt className="text-muted">Wi-Fi</dt><dd><Led color={signalTone(r.signal)}><span className="font-mono text-ink">{r.signal} dBm</span>{r.ap ? <span className="text-muted"> · {r.ap}</span> : null}</Led></dd></>}
          <dt className="text-muted">Speed now</dt>
          <dd className="font-mono text-ink">{r.cap_bps ? <>{mbps(r.down_bps)} <span className="text-muted">of {mbps(r.cap_bps)}</span></> : <span className="text-warn-ink">No limit on the router</span>}</dd>
          <dt className="text-muted">Online for</dt><dd className="text-ink">{since(r.uptime)}</dd>
          <dt className="text-muted">IP</dt><dd className="font-mono text-ink">{r.ip}</dd>
          <dt className="text-muted">Router</dt><dd className="truncate text-ink">{r.router}</dd>
        </dl>
      ) : (
        <p className="mt-2 text-sm text-ink-2">{data.last_seen_at ? `Last seen online ${relative(data.last_seen_at)}.` : "Not seen online since Syltech started watching."}</p>
      )}
      {data.issues.length > 0 && (
        <ul className="mt-3 border-t border-line pt-1">
          {data.issues.map((i) => <IssueRow key={i.id} i={i} compact />)}
        </ul>
      )}
    </section>
  );
}
