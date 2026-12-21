"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { Download, Gauge, Info, PlugZap, Search } from "lucide-react";

import { Tile } from "@/components/bars";
import { since } from "@/components/customer-health";
import { Pager } from "@/components/pager";
import { Alert, cx, Led, PageHeader, Segmented, Spinner } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { relative, STATE_LABEL, type SubState } from "@/lib/subscribers";
import { useSession } from "@/lib/session";

type Kind = "all" | "pppoe" | "hotspot";
type Status = "all" | "online" | "offline" | "offline3d" | "near" | "disabled" | "unknown";
type Row = {
  sub: string | null; kind: "pppoe" | "hotspot" | ""; name: string; login: string; phone: string; ip: string; mac: string; device: string;
  uptime: number | null; router: string; router_id: string | null; down_bytes: number; up_bytes: number;
  down_bps: number; up_bps?: number; plan_kbps: number | null; plan_up_kbps: number | null; package: string; sessions: number;
  state: SubState | "unknown"; online: boolean; expires_at: string | null; last_seen_at: string | null;
  issues: number; near: boolean; offline3d: boolean;
};
type Monitor = {
  summary: { accounts: number; online: number; offline: number; offline3d: number; near: number; unknown: number;
    disabled: number; down_bps: number; up_bps?: number; down_bytes?: number; up_bytes?: number; traffic_bytes: number; sessions: number };
  routers: { id: string; name: string; status: string; site: string }[];
  watched: number; router_count: number; restarted?: boolean; items: Row[]; total: number;
};

const mbps = (bps: number) => (bps >= 1e6 ? `${(bps / 1e6).toFixed(1)} Mbps` : bps ? `${Math.round(bps / 1e3)} kbps` : "0");
const bytes = (b: number) =>
  b >= 1e9 ? `${(b / 1e9).toFixed(2)} GB` : b >= 1e6 ? `${(b / 1e6).toFixed(1)} MB` : b >= 1e3 ? `${Math.round(b / 1e3)} KB` : `${b} B`;
const PAGE = 50;

export default function MonitorPage() {
  const { isp } = useSession();
  const [kind, setKind] = useState<Kind>("all");
  const [router, setRouter] = useState("");
  const [status, setStatus] = useState<Status>("all");
  const [typed, setTyped] = useState("");
  const [q, setQ] = useState("");
  const [page, setPage] = useState(1);
  const [auto, setAuto] = useState(true);
  const [msg, setMsg] = useState("");
  useEffect(() => { const t = setTimeout(() => { setQ(typed.trim()); setPage(1); }, 250); return () => clearTimeout(t); }, [typed]);
  useEffect(() => setPage(1), [kind, router, status]);

  const qs = new URLSearchParams({ kind, status, page: String(page), page_size: String(PAGE) });
  if (router) qs.set("router", router);
  if (q) qs.set("q", q);
  const path = `/analytics/live/monitor?${qs}`;
  const { data, error } = usePoll(() => api<Monitor>(path), auto ? 30_000 : 3_600_000, [path], `monitor:${path}`);
  const s = data?.summary;
  const canCut = ["owner", "admin", "technician", "support"].includes(isp?.role ?? "");

  async function csv() {
    const all = new URLSearchParams(qs); all.set("page", "1"); all.set("page_size", "5000");
    const d = await api<Monitor>(`/analytics/live/monitor?${all}`);
    const head = ["Name", "Login", "Phone", "Status", "Package", "Plan Mbps", "Download now Mbps", "Upload now Mbps", "IP", "MAC", "Router", "Online for", "Downloaded", "Uploaded", "Last seen", "Expires"];
    const lines = d.items.map((r) => [r.name, r.login, r.phone, r.online ? "online" : "offline", r.package, r.plan_kbps ? (r.plan_kbps / 1000).toFixed(1) : "",
      (r.down_bps / 1e6).toFixed(2), ((r.up_bps ?? 0) / 1e6).toFixed(2), r.ip, r.mac, r.router, r.uptime ? since(r.uptime) : "", bytes(r.down_bytes), bytes(r.up_bytes),
      r.last_seen_at ?? "", r.expires_at ?? ""].map((v) => `"${String(v).replace(/"/g, '""')}"`).join(","));
    const url = URL.createObjectURL(new Blob([[head.join(","), ...lines].join("\n")], { type: "text/csv" }));
    const a = Object.assign(document.createElement("a"), { href: url, download: `live-${kind}-${new Date().toISOString().slice(0, 10)}.csv` });
    a.click(); URL.revokeObjectURL(url);
  }

  async function cut(r: Row) {
    if (!r.router_id) return;
    setMsg("");
    try {
      await api("/analytics/live/monitor/disconnect", { method: "POST", body: { router_id: r.router_id, kind: r.kind || kind, login: r.login } });
      setMsg(`${r.name || r.login} was disconnected. Their device usually reconnects within a minute.`);
    } catch (e) { setMsg(e instanceof ApiError ? e.message : "Couldn't disconnect them."); }
  }

  const FILTERS: { value: Status; label: string; n?: number }[] = [
    { value: "all", label: "Everyone", n: s ? s.accounts + s.unknown : undefined }, { value: "online", label: "Online", n: s?.online },
    { value: "offline", label: "Offline", n: s?.offline }, { value: "offline3d", label: "Offline 3+ days", n: s?.offline3d },
    { value: "near", label: "Near their plan's limit", n: s?.near }, { value: "disabled", label: "Expired or off", n: s?.disabled },
    ...(s?.unknown ? [{ value: "unknown" as Status, label: "Not in Syltech", n: s.unknown }] : []),
  ];

  return (
    <>
      <PageHeader title="Live monitor" description="Every account on your routers, online or not: who's connected, how fast, and how much they've used. Read from the routers every minute."
        actions={<Link href="/speed-test" className="inline-flex h-10 items-center gap-2 rounded-lg border border-line-strong px-4 text-sm hover:border-ink/40"><Gauge size={16} /> Speed test</Link>} />

      <div className="mb-4 flex flex-wrap items-center gap-3">
        <div data-tour="monitor-kind">
          <Segmented label="Kind" value={kind} onChange={(k) => { setKind(k); setRouter(""); }}
            options={[{ value: "all", label: "All" }, { value: "pppoe", label: "PPPoE (home)" }, { value: "hotspot", label: "Hotspot" }]} />
        </div>
        <div role="tablist" aria-label="Router" data-tour="monitor-routers" className="flex flex-wrap gap-1.5">
          {[{ id: "", name: "All routers", status: "online" }, ...(data?.routers ?? [])].map((r) => (
            <button key={r.id} role="tab" aria-selected={router === r.id} onClick={() => setRouter(r.id)}
              className={cx("inline-flex h-8 items-center gap-2 rounded-md border px-3 text-sm", router === r.id ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>
              {r.id && <span className={cx("size-1.5 rounded-full", r.status === "online" ? "bg-led-green" : "bg-led-red")} />}{r.name}
            </button>
          ))}
        </div>
      </div>

      <section data-tour="monitor-summary" className="mb-4 grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" aria-label="Summary">
        <Tile label="Online now" value={s ? `${s.online} / ${s.accounts}` : "…"} tone={s && s.online ? "green" : undefined}
          hint={s ? `${s.offline} offline${s.offline3d ? ` · ${s.offline3d} for 3+ days` : ""}` : " "} />
        <Tile label="Speed right now · down / up" value={s ? `${mbps(s.down_bps)} / ${mbps(s.up_bps ?? 0)}` : "…"}
          hint={s ? `How fast everyone is using the internet at this moment (read each minute), not data used · ${s.sessions} session${s.sessions === 1 ? "" : "s"}` : " "} />
        <Tile label="Used this session · down / up" value={s ? (s.down_bytes != null ? `${bytes(s.down_bytes)} / ${bytes(s.up_bytes ?? 0)}` : bytes(s.traffic_bytes)) : "…"}
          hint={s ? `${bytes(s.traffic_bytes)} in total, since each connected` : " "} />
        <Tile label="Near their limit" value={s ? String(s.near) : "…"} tone={s?.near ? "amber" : undefined}
          hint={kind === "hotspot" ? `${data?.routers.filter((r) => r.status === "online").length ?? 0} hotspot router(s) online` : "Using 90%+ of their plan right now"} />
      </section>

      <div className="mb-3 flex flex-wrap items-center gap-2" aria-label="Filter">
        {FILTERS.map((f) => (
          <button key={f.value} onClick={() => setStatus(f.value)} aria-pressed={status === f.value}
            className={cx("inline-flex h-8 items-center gap-2 rounded-md border px-3 text-sm", status === f.value ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>
            {f.label}{f.n !== undefined && <span className="tabular-nums opacity-70">{f.n}</span>}
          </button>
        ))}
      </div>
      <div className="mb-4 flex flex-wrap items-center gap-3">
        <label className="relative min-w-60 flex-1 sm:max-w-sm">
          <span className="sr-only">Search</span>
          <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
          <input value={typed} onChange={(e) => setTyped(e.target.value)} placeholder="Name, login, phone, IP or MAC"
            className="h-10 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none" />
        </label>
        <label className="flex items-center gap-2 text-sm text-ink-2"><input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} /> Refresh every 30 s</label>
        <button onClick={csv} className="ml-auto inline-flex h-10 items-center gap-2 rounded-lg border border-line-strong px-3 text-sm hover:border-ink/40"><Download size={15} /> CSV</button>
      </div>

      {msg && <div className="mb-3"><Alert tone="teal">{msg}</Alert></div>}
      {error instanceof ApiError && <div className="mb-3"><Alert>{error.message}</Alert></div>}
      {data && data.router_count > data.watched && (
        <p className="mb-3 text-xs text-muted">{data.restarted
          ? `Syltech was updated a moment ago and ${data.router_count - data.watched === 1 ? "a router is" : `${data.router_count - data.watched} routers are`} reconnecting, usually within 3 minutes. Customers on ${data.router_count - data.watched === 1 ? "it" : "them"} show as offline until then; their internet isn't affected.`
          : `${data.router_count - data.watched} router${data.router_count - data.watched === 1 ? " isn't" : "s aren't"} reporting right now, so their customers show as offline. Check the router's internet and power.`}</p>
      )}

      {!data ? <Spinner label="Reading your routers" /> : (
        <div className="panel overflow-x-auto" data-tour="monitor-table">
          <table className="w-full min-w-[980px] text-sm">
            <thead className="border-b border-line text-left text-xs text-muted">
              <tr>{["Customer", "Status", "IP · MAC", "Online for", "Used down / up", "Speed now down / up", "Package", ""].map((h) => <th key={h} className="px-4 py-3 font-normal">{h}</th>)}</tr>
            </thead>
            <tbody className="divide-y divide-line">
              {data.items.length === 0 && <tr><td colSpan={8} className="px-4 py-8 text-center text-ink-2">No one matches.</td></tr>}
              {data.items.map((r) => {
                const pct = r.plan_kbps ? Math.min(100, (r.down_bps / (r.plan_kbps * 1000)) * 100) : 0;
                return (
                  <tr key={`${r.sub ?? r.login}-${r.router_id ?? ""}`} className="align-top">
                    <td className="px-4 py-3">
                      <div className="text-ink">{r.name || r.login}</div>
                      <div className="font-mono text-xs text-muted">{r.login}{r.phone ? ` · ${r.phone}` : ""}</div>
                      {kind === "all" && r.kind && <div className="text-xs text-muted">{r.kind === "pppoe" ? "PPPoE (home)" : "Hotspot"}</div>}
                    </td>
                    <td className="px-4 py-3">
                      {r.online ? <Led color={r.issues ? "amber" : "green"}>Online{r.router ? ` · ${r.router}` : ""}</Led>
                        : <Led color={r.state === "active" || r.state === "expiring" ? "red" : "off"}>Offline</Led>}
                      {!r.online && <div className="mt-0.5 text-xs text-muted">{r.last_seen_at ? `seen ${relative(r.last_seen_at)}` : "never seen"}
                        {r.state !== "active" && r.state !== "unknown" ? ` · ${STATE_LABEL[r.state as SubState].toLowerCase()}` : ""}</div>}
                    </td>
                    <td className="px-4 py-3 font-mono text-xs text-ink-2">{r.ip || "—"}<div className="text-muted">{r.mac || ""}</div></td>
                    <td className="px-4 py-3 text-ink-2">{r.online && r.uptime ? since(r.uptime) : "—"}</td>
                    <td className="px-4 py-3 font-mono text-xs text-ink-2">{r.online ? <>↓ {bytes(r.down_bytes)}<div className="text-muted">↑ {bytes(r.up_bytes)}</div></> : "—"}</td>
                    <td className="px-4 py-3">
                      {r.online ? (
                        <div className="w-36">
                          <div className="flex justify-between font-mono text-xs"><span className="text-ink">↓ {mbps(r.down_bps)}</span>
                            <span className="text-muted">{r.plan_kbps ? `of ${(r.plan_kbps / 1000).toFixed(r.plan_kbps % 1000 ? 1 : 0)}M` : "no limit"}</span></div>
                          <div className="mt-1 h-1.5 overflow-hidden rounded-full bg-line" role="img" aria-label={`${Math.round(pct)}% of plan`}>
                            <span className={cx("block h-full", pct >= 90 ? "bg-led-amber" : "bg-led-green")} style={{ width: `${pct}%` }} />
                          </div>
                          <div className="mt-1 flex justify-between font-mono text-xs"><span className="text-ink-2">↑ {mbps(r.up_bps ?? 0)}</span>
                            <span className="text-muted">{r.plan_up_kbps ? `of ${(r.plan_up_kbps / 1000).toFixed(r.plan_up_kbps % 1000 ? 1 : 0)}M` : ""}</span></div>
                        </div>
                      ) : <span className="text-muted">—</span>}
                    </td>
                    <td className="px-4 py-3 text-ink-2">{r.package || <span className="text-muted">{r.sub ? "No package" : "Not in Syltech"}</span>}</td>
                    <td className="px-4 py-3">
                      <div className="flex justify-end gap-1">
                        {r.sub && <Link href={`/subscribers/${r.sub}`} title="Customer details" aria-label={`Details for ${r.name || r.login}`}
                          className="grid size-8 place-items-center rounded-md border border-line-strong text-ink-2 hover:text-ink"><Info size={15} /></Link>}
                        {r.sub && <Link href={`/speed-test?customer=${r.sub}`} title="Speed test" aria-label={`Speed test ${r.name || r.login}`}
                          className="grid size-8 place-items-center rounded-md border border-line-strong text-ink-2 hover:text-ink"><Gauge size={15} /></Link>}
                        {canCut && r.online && r.router_id && (
                          <button onClick={() => cut(r)} title="Disconnect" aria-label={`Disconnect ${r.name || r.login}`}
                            className="grid size-8 place-items-center rounded-md border border-line-strong text-ink-2 hover:border-danger-ink hover:text-danger-ink"><PlugZap size={15} /></button>
                        )}
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          <Pager page={page} pageSize={PAGE} total={data.total} onPage={setPage} noun="accounts" className="border-t border-line" />
        </div>
      )}
    </>
  );
}
