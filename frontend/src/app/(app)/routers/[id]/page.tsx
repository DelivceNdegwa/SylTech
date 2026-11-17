"use client";

import Link from "next/link";
import { useParams, useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { ArrowLeft, Check, Copy, KeyRound, Pencil, Power, RefreshCw, Trash2 } from "lucide-react";

import { EditRouter } from "@/components/edit-router";
import { RouterWifi } from "@/components/wifi-name";
import { NotConnecting } from "@/components/not-connecting";
import { Sparkline } from "@/components/sparkline";
import { LocationEditor } from "@/components/location-editor";
import { Crops, Readout, TileHead } from "@/components/telemetry";
import { CLIENT_KINDS, RouterScene, type TunnelStage } from "@/components/three/router-scene";
import { DailyBars, HourBars, IncidentLog } from "@/components/reliability";
import { Alert, Button, cx, Led, Segmented, Spinner } from "@/components/ui";
import { dur, pctText, type Reliability } from "@/lib/analytics";
import { api, ApiError } from "@/lib/api";
import {
  bytes,
  fmtBps,
  MODE_LABEL,
  forget,
  type RouterDetail,
  type RouterSample,
  shortModel,
  STATUS_LABEL,
  STATUS_LED,
  statsOf,
  timeAgo,
  usePoll,
} from "@/lib/routers";
import { useSession } from "@/lib/session";

const NAIROBI = { timeZone: "Africa/Nairobi" } as const;

export default function RouterDetailPage() {
  const { id } = useParams<{ id: string }>();
  const [fast, setFast] = useState(true);
  const { data: r, error, refresh, setData } = usePoll(() => api<RouterDetail>(`/routers/${id}`), fast ? 2000 : 10000, [id], `router:${id}`);

  useEffect(() => {
    if (r) setFast(r.enabled && r.status !== "online");
  }, [r]);

  if (error instanceof ApiError && error.status === 404) {
    return (
      <div className="max-w-xl">
        <Alert>This router doesn&rsquo;t exist or was removed.</Alert>
        <Link href="/routers" className="mt-4 inline-block text-ink underline">Back to routers</Link>
      </div>
    );
  }
  if (!r) return <Spinner label="Loading router" />;

  // Show the walkthrough until the router has connected once, and again after credentials are replaced.
  const needsSetup = !r.first_online_at || r.status === "pending";

  return (
    <>
      <Link href="/routers" className="mb-4 inline-flex items-center gap-1.5 font-mono text-xs text-ink-2 hover:text-ink">
        <ArrowLeft size={14} /> ROUTERS
      </Link>
      <header className="mb-4 flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-2xl font-semibold text-ink">{r.name}</h1>
          <div className="mt-1.5 flex flex-wrap items-center gap-x-5 gap-y-1 font-mono text-xs text-ink-2">
            <Led color={STATUS_LED[r.status]} blink={r.status === "connecting"}><span className="font-mono text-xs">{STATUS_LABEL[r.status]}</span></Led>
            {r.site && <span>{r.site}</span>}
            <span>{MODE_LABEL[r.mode]}</span>
            <span className="tabular-nums">TUNNEL {r.vpn_ip ?? r.host}</span>
            {r.enabled && r.down_since && <span className="text-danger-ink">DOWN {dur((Date.now() - new Date(r.down_since).getTime()) / 1000).toUpperCase()}</span>}
          </div>
          {!r.enabled && (
            <p className="mt-2 text-sm text-warn-ink">Marked as not in use: Syltech isn&rsquo;t checking this router, recording downtime or sending alerts for it, and it&rsquo;s hidden from the dashboard and the public map.</p>
          )}
        </div>
        <Actions r={r} onChange={(next) => (next ? setData(next) : refresh())} />
      </header>

      {needsSetup ? <ConnectFlow r={r} /> : <Connected r={r} />}
    </>
  );
}

/* =============================================================================================== */
/* Connected: 3D router with port detail + statistics                                              */
/* =============================================================================================== */

function Connected({ r }: { r: RouterDetail }) {
  const s = statsOf(r);
  const [hoverPort, setHoverPort] = useState<number | null>(null);
  const [pinned, setPinned] = useState<number | null>(null);
  const shown = hoverPort ?? pinned;
  const port = shown !== null ? s.ports[shown] : null;
  const { data: samples } = usePoll(() => api<RouterSample[]>(`/routers/${r.id}/samples?hours=6`), 60000, [r.id], `samples:${r.id}`);
  const series = (k: keyof RouterSample) => (samples ?? []).map((x) => Number(x[k] ?? 0));
  const traffic = (samples ?? []).map((x) => x.rx_bps + x.tx_bps);
  const thr = fmtBps(s.rxBps + s.txBps);
  const memUsed = r.memory_total && r.memory_free !== null ? r.memory_total - r.memory_free : null;
  const memPct = memUsed !== null && r.memory_total ? Math.round((memUsed / r.memory_total) * 100) : null;

  return (
    <div className="flex flex-col gap-1.5">
      <div className="grid gap-1.5 xl:grid-cols-[minmax(0,1.7fr)_minmax(0,1fr)]">
        {/* the router */}
        <section className="panel overflow-hidden" aria-label="Router in 3D">
          <div className="dark-island relative h-[460px] bg-[radial-gradient(ellipse_at_50%_58%,#262626_0%,#090909_64%)]">
            <RouterScene className="absolute inset-0" status={r.status} ports={s.ports}
              clients={s.clients} connections={s.connections} throughputBps={s.rxBps + s.txBps}
              hoveredPort={shown} onPortHover={setHoverPort} onPortSelect={(i) => setPinned((p) => (p === i ? null : i))}
              label={`${r.name}: ${STATUS_LABEL[r.status]}, ${s.clients.total} clients, ${s.connections} connections`} />
            <Crops />
            <div className="pointer-events-none absolute left-11 top-6 font-mono text-[0.7rem] leading-[1.75] text-ink-2">
              <div>UNIT {(r.identity || r.name).toUpperCase()}</div>
              <div>MODEL {shortModel(r) || "—"}</div>
              <div>ROS {r.ros_version.replace(/\s*\(.*\)/, "") || "—"}</div>
            </div>
            <div className="pointer-events-none absolute right-11 top-6 text-right font-mono text-[0.7rem] leading-[1.75] text-ink-2">
              <div>CLIENTS {s.clients.total}</div>
              <div>CONNECTIONS {s.connections.toLocaleString()}</div>
              <div className={s.errorsDelta ? "text-led-red" : undefined}>NEW ERRORS {s.errorsDelta}</div>
            </div>

            {/* port detail card */}
            {port ? (
              <div className="absolute bottom-16 right-6 w-60 rounded-[6px] border border-line-strong bg-black/85 px-4 py-3 font-mono text-[0.72rem] backdrop-blur" aria-live="polite">
                <div className="flex items-center justify-between">
                  <span className="text-[0.85rem] text-ink">{port.name}</span>
                  <span className={!port.running || r.status !== "online" ? "text-muted" : (port.errors_delta ?? 0) > 0 ? "text-led-red" : "text-led-green"}>
                    {!port.running ? "No link" : (port.errors_delta ?? 0) > 0 ? "Errors" : "Link up"}
                  </span>
                </div>
                <dl className="mt-2.5 grid grid-cols-2 gap-x-3 gap-y-1.5 text-ink-2">
                  <dt>Download</dt><dd className="text-right text-ink">{(() => { const b = fmtBps(port.rx_bps); return `${b.value} ${b.unit}`; })()}</dd>
                  <dt>Upload</dt><dd className="text-right text-ink">{(() => { const b = fmtBps(port.tx_bps); return `${b.value} ${b.unit}`; })()}</dd>
                  <dt>New errors</dt><dd className={cx("text-right", (port.errors_delta ?? 0) > 0 ? "text-led-red" : "text-ink")}>{port.errors_delta ?? 0}</dd>
                  <dt>Errors total</dt><dd className="text-right text-ink">{port.errors ?? 0}</dd>
                </dl>
                {pinned === shown && <p className="mt-2 text-[0.65rem] text-muted">Pinned. Click the port again to release.</p>}
              </div>
            ) : (
              <p className="pointer-events-none absolute bottom-16 right-6 font-mono text-[0.68rem] text-muted">Hover or click a port for details</p>
            )}

            {/* port chips */}
            <div className="absolute bottom-5 left-11 right-6 flex flex-wrap gap-1.5">
              {s.ports.map((p, i) => {
                const err = (p.errors_delta ?? 0) > 0 && r.status === "online";
                const up = p.running && r.status === "online";
                return (
                  <button key={p.name} onMouseEnter={() => setHoverPort(i)} onMouseLeave={() => setHoverPort(null)}
                    onFocus={() => setHoverPort(i)} onBlur={() => setHoverPort(null)}
                    onClick={() => setPinned((x) => (x === i ? null : i))} aria-pressed={pinned === i}
                    className={cx("flex items-center gap-1.5 rounded-[4px] border px-2 py-1 font-mono text-[0.68rem]",
                      shown === i ? "border-ink bg-ink text-page" : "border-line-strong bg-black/60 text-ink-2 hover:text-ink")}>
                    <span className={cx("size-1.5 rounded-full", err ? "bg-led-red" : up ? "bg-led-green" : "bg-led-off")} />
                    {p.name}
                  </button>
                );
              })}
            </div>
          </div>
        </section>

        {/* clients by kind + device */}
        <div className="grid gap-1.5">
          <section className="panel px-5 py-5" aria-labelledby="cl-h">
            <TileHead id="cl-h" title="Clients" note="right now" />
            <div className="mt-2"><Readout value={s.clients.total} unit="connected" /></div>
            <ul className="mt-4 space-y-2">
              {CLIENT_KINDS.map((k) => (
                <li key={k.key} className="grid grid-cols-[auto_1fr_auto] items-center gap-3 font-mono text-[0.72rem]">
                  <span className="size-2 rounded-full" style={{ background: k.css }} aria-hidden />
                  <span className="text-ink-2">{k.label}</span>
                  <span className="text-ink">{s.clients[k.key]}</span>
                </li>
              ))}
            </ul>
            <p className="mt-4 font-mono text-[0.65rem] text-muted">Each dot around the router is one client.</p>
          </section>
          <section className="panel px-5 py-5" aria-labelledby="dev-h">
            <TileHead id="dev-h" title="Device" note={`checked ${timeAgo(r.last_seen_at)}`} />
            <dl className="mt-3 grid grid-cols-2 gap-x-4 gap-y-2 font-mono text-[0.72rem]">
              {([
                ["CPU", r.cpu_load === null ? "—" : `${r.cpu_load}%`],
                ["Memory", memPct === null ? "—" : `${memPct}% of ${bytes(r.memory_total)}`],
                ["Uptime", r.uptime || "—"],
                ["Architecture", r.architecture || "—"],
                ["Serial", r.serial || "—"],
                ["Handshake", timeAgo(r.last_handshake_at)],
              ] as const).map(([k, v]) => (
                <div key={k} className="contents">
                  <dt className="text-muted">{k}</dt>
                  <dd className="text-right text-ink">{v}</dd>
                </div>
              ))}
            </dl>
          </section>
        </div>
      </div>

      <RouterReliability id={r.id} />
      <RouterWifiPanel r={r} />
      <RouterLocation r={r} />

      {/* trends */}
      <div className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4">
        <Trend title="Clients" value={s.clients.total} unit="now" values={series("clients")} />
        <Trend title="Connections" value={s.connections.toLocaleString()} unit="tracked" values={series("connections")} />
        <Trend title="Traffic" value={thr.value} unit={thr.unit} values={traffic} />
        <Trend title="New errors" value={s.errorsDelta} unit="last check" values={series("errors_delta")} alert={s.errorsDelta > 0} />
      </div>

      <div className="grid gap-1.5 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <Timeline r={r} />
        <details className="panel group px-5 py-4">
          <summary className="cursor-pointer list-none font-mono text-xs text-ink-2 hover:text-ink">SHOW THE SETUP SCRIPT AGAIN</summary>
          <div className="mt-4"><ScriptBox routerId={r.id} /></div>
        </details>
      </div>
    </div>
  );
}

function Trend({ title, value, unit, values, alert }: { title: string; value: React.ReactNode; unit: string; values: number[]; alert?: boolean }) {
  return (
    <section className={cx("panel px-5 py-4", alert && "border-led-red/50")}>
      <TileHead title={title} note="6 h" />
      <div className={cx("mt-1", alert && "[&_.readout]:text-led-red")}><Readout value={value} unit={unit} size="md" /></div>
      <Sparkline className="mt-2" values={values} label={`${title}, last 6 hours`} />
    </section>
  );
}

/* =============================================================================================== */
/* Registration walkthrough                                                                       */
/* =============================================================================================== */

function ConnectFlow({ r }: { r: RouterDetail }) {
  const [copied, setCopied] = useState(false);
  const [inTerminal, setInTerminal] = useState(false);
  const stage: TunnelStage = r.status === "online" ? "online" : r.status === "connecting" || r.status === "error" ? "up" : "waiting";
  // Steps the person does, then steps Syltech confirms from live data.
  const steps = [
    { key: "open", title: "Open the router's terminal", body: "In Winbox or WebFig, click New Terminal. If it asks about a licence or a new password, finish that first.", done: inTerminal || copied || stage !== "waiting" },
    { key: "copy", title: "Copy the setup script", body: "One click copies it. It only adds items named “syltech”, and it's safe to paste again.", done: copied || stage !== "waiting" },
    { key: "paste", title: "Paste it and press Enter", body: "The router opens a secure tunnel to Syltech by itself.", done: stage !== "waiting" },
    { key: "tunnel", title: "Secure tunnel", body: stage === "waiting" ? "Waiting for the router to dial in…" : `Tunnel up ${timeAgo(r.last_handshake_at)}`, done: stage !== "waiting", auto: true },
    { key: "login", title: "Syltech login", body: r.status === "error" ? r.last_error || "The router refused the login." : stage === "online" ? "Logged in" : "Logging in to the router…", done: stage === "online", auto: true, failed: r.status === "error" },
  ];
  const current = steps.findIndex((s) => !s.done);
  // Opens the troubleshooting by itself after 2 minutes of waiting once they've pasted (or 10 since it was added).
  const [waitedLong, setWaitedLong] = useState(false);
  useEffect(() => {
    if (stage !== "waiting") return;
    const since = Date.now() - new Date(r.created_at).getTime();
    const wait = copied ? 120_000 : Math.max(0, 600_000 - since);
    const t = setTimeout(() => setWaitedLong(true), wait);
    return () => clearTimeout(t);
  }, [stage, copied, r.created_at]);

  return (
    <div className="grid gap-1.5 xl:grid-cols-[minmax(0,1fr)_minmax(0,1.25fr)]">
      <section className="panel px-5 py-5" aria-labelledby="walk-h">
        <TileHead id="walk-h" title={`Connect ${r.name}`} note="about 1 minute" />
        <ol className="mt-5">
          {steps.map((s, i) => {
            const active = i === current;
            return (
              <li key={s.key} className="relative flex gap-4 pb-6 last:pb-0">
                {i < steps.length - 1 && <span aria-hidden className={cx("absolute left-[13px] top-8 h-[calc(100%-26px)] w-px", s.done ? "bg-ink" : "bg-line-strong")} />}
                <span aria-hidden className={cx("relative z-10 flex size-[27px] shrink-0 items-center justify-center rounded-full border font-mono text-[0.7rem]",
                  s.done ? "border-ink bg-ink text-page" : s.failed ? "border-led-red text-led-red" : active ? (s.auto ? "border-led-amber text-led-amber" : "border-ink text-ink") : "border-line-strong text-muted")}>
                  {s.done ? <Check size={14} strokeWidth={3} /> : active && s.auto && !s.failed ? <span className="size-2 rounded-full bg-led-amber led-blink" /> : String(i + 1).padStart(2, "0")}
                </span>
                <div className="min-w-0 flex-1">
                  <p className={cx("font-medium", s.done || active ? "text-ink" : "text-muted")}>{s.title}</p>
                  <p className={cx("mt-0.5 text-sm", s.failed ? "text-led-red" : "text-ink-2")}>{s.body}</p>
                  {s.key === "open" && active && (
                    <Button variant="secondary" className="mt-3 h-8 text-sm" onClick={() => setInTerminal(true)}>I&rsquo;m in the terminal</Button>
                  )}
                  {s.key === "copy" && (active || copied) && stage === "waiting" && (
                    <div className="mt-3"><ScriptBox routerId={r.id} onCopied={() => setCopied(true)} /></div>
                  )}
                </div>
              </li>
            );
          })}
        </ol>
        {stage === "waiting" && <NotConnecting routerId={r.id} routerName={r.name} startOpen={waitedLong} />}
      </section>

      <section className="panel overflow-hidden" aria-label="Live connection">
        <div className="dark-island relative h-[520px] bg-[radial-gradient(ellipse_at_45%_55%,#242424_0%,#080808_64%)]">
          <RouterScene className="absolute inset-0" status={r.status} ports={r.ports} tunnel={stage}
            label={`${r.name}: ${stage === "waiting" ? "waiting for the tunnel" : stage === "up" ? "tunnel up, verifying" : "online"}`} />
          <Crops />
          <div className="pointer-events-none absolute left-11 top-6 font-mono text-[0.7rem] leading-[1.75] text-ink-2">
            <div>SYLTECH CORE</div>
            <div>{r.tunnel === "openvpn" ? "ENDPOINT OPENVPN · TCP 1194" : "ENDPOINT WIREGUARD · UDP 51820"}</div>
          </div>
          <div className="pointer-events-none absolute bottom-6 left-11 right-11 flex items-center justify-between font-mono text-[0.72rem]">
            <span className="text-ink-2">YOUR ROUTER · {r.vpn_ip}</span>
            <span className={stage === "online" ? "text-led-green" : stage === "up" ? "text-led-amber" : "text-ink-2"}>
              {stage === "waiting" ? "SEARCHING FOR TUNNEL…" : stage === "up" ? "TUNNEL UP · VERIFYING" : "ONLINE"}
            </span>
          </div>
        </div>
      </section>
    </div>
  );
}

type ScriptVersion = "auto" | "7" | "6";

/** The setup script. Default: one paste for any RouterOS (it detects 6 or 7 and downloads the matching setup).
 * "Paste it all instead" gives the full script for a chosen version, for routers that can't download (no DNS,
 * very old RouterOS 6). */
function ScriptBox({ routerId, onCopied }: { routerId: string; onCopied?: () => void }) {
  const [version, setVersion] = useState<ScriptVersion>("auto");
  const [script, setScript] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [err, setErr] = useState("");
  useEffect(() => {
    setScript(null);
    api<{ script: string }>(`/routers/${routerId}/setup-script?version=${version}`)
      .then((d) => setScript(d.script))
      .catch((e) => setErr(e instanceof ApiError ? e.message : "Couldn't load the script."));
  }, [routerId, version]);

  async function copy() {
    if (!script) return;
    await navigator.clipboard.writeText(script);
    setCopied(true);
    onCopied?.();
    setTimeout(() => setCopied(false), 2500);
  }

  if (err) return <Alert>{err}</Alert>;
  return (
    <div className="flex flex-col gap-2">
      <div className="overflow-hidden rounded-[6px] border border-line-strong bg-page">
        <div className="flex items-center justify-between gap-3 border-b border-line px-3 py-2">
          <span className="font-mono text-[0.68rem] text-muted">
            {version === "auto" ? "WORKS ON ROUTEROS 6 AND 7" : `ROUTEROS ${version} SCRIPT`}
          </span>
          <Button variant={copied ? "secondary" : "primary"} className="h-8 px-3 text-sm" onClick={copy} disabled={!script}>
            {copied ? <><Check size={15} /> Copied</> : <><Copy size={15} /> Copy script</>}
          </Button>
        </div>
        <pre className="max-h-56 overflow-auto whitespace-pre-wrap break-all px-3 py-3 font-mono text-[0.72rem] leading-relaxed text-ink-2">{script ?? "Loading…"}</pre>
      </div>
      {version === "auto" ? (
        <p className="text-xs text-muted">
          It checks your RouterOS version and sets up the right tunnel by itself. Router can&rsquo;t download it (no DNS, very old RouterOS)?{" "}
          <button type="button" className="underline underline-offset-2 hover:text-ink" onClick={() => setVersion("7")}>Paste the full script instead</button>.
        </p>
      ) : (
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
          <span>Full script for</span>
          {(["7", "6"] as const).map((v) => (
            <button key={v} type="button" aria-pressed={version === v} onClick={() => setVersion(v)}
              className={cx("rounded-md border px-2 py-0.5", version === v ? "border-ink text-ink" : "border-line-strong hover:text-ink")}>RouterOS {v}</button>
          ))}
          <span>· your version is at the bottom of WinBox.</span>
          <button type="button" className="underline underline-offset-2 hover:text-ink" onClick={() => setVersion("auto")}>Back to the one-paste script</button>
        </div>
      )}
    </div>
  );
}

/* =============================================================================================== */
/* Activity + actions                                                                             */
/* =============================================================================================== */

function Timeline({ r }: { r: RouterDetail }) {
  const color = (k: string) =>
    k === "online" ? "bg-led-green" : k === "offline" || k === "error" ? "bg-led-red" : k === "connecting" ? "bg-led-amber" : "bg-ink";
  return (
    <section className="panel px-5 py-5" aria-labelledby="tl-h">
      <TileHead id="tl-h" title="Activity" note="latest first" />
      <ol className="mt-4 space-y-3.5">
        {r.events.map((e, i) => (
          <li key={i} className="flex gap-3">
            <span className={cx("mt-1.5 size-2 shrink-0 rounded-full", color(e.kind))} aria-hidden />
            <div>
              <p className="text-sm text-ink">{e.message}</p>
              <p className="font-mono text-[0.68rem] text-muted">{new Date(e.created_at).toLocaleString("en-KE", { ...NAIROBI, dateStyle: "medium", timeStyle: "short" })}</p>
            </div>
          </li>
        ))}
      </ol>
    </section>
  );
}

function Actions({ r, onChange }: { r: RouterDetail; onChange: (next?: RouterDetail) => void }) {
  const router = useRouter();
  const { reload, isp } = useSession();
  const [busy, setBusy] = useState<string | null>(null);
  const [confirm, setConfirm] = useState<"rotate" | "delete" | "disable" | null>(null);
  const [err, setErr] = useState("");
  const canAdmin = isp && ["owner", "admin"].includes(isp.role);
  const canEdit = isp?.access?.routers === "write";
  // ?edit=1 (the Edit link in the routers table) opens the drawer straight away
  const [editing, setEditing] = useState(() => typeof window !== "undefined" && new URLSearchParams(window.location.search).get("edit") === "1");

  async function run(kind: string, fn: () => Promise<void>) {
    setBusy(kind);
    setErr("");
    try {
      await fn();
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Something went wrong. Try again.");
    } finally {
      setBusy(null);
      setConfirm(null);
    }
  }

  if (confirm === "disable") {
    return (
      <div className="panel flex flex-wrap items-center gap-3 px-4 py-3" role="alertdialog" aria-label="Confirm">
        <p className="max-w-sm text-sm text-ink">Stop using {r.name} in Syltech? This doesn&rsquo;t turn the router off: Syltech just stops checking it, recording downtime and sending alerts, and it leaves the dashboard and the public map. Its settings and history stay, and you can start again any time.</p>
        <Button variant="ghost" className="h-9" onClick={() => setConfirm(null)}>Cancel</Button>
        <Button className="h-9" loading={busy === "disable"}
          onClick={() => run("disable", async () => onChange(await api<RouterDetail>(`/routers/${r.id}`, { method: "PATCH", body: { enabled: false } })))}>
          Stop using it
        </Button>
      </div>
    );
  }

  if (confirm) {
    const isDelete = confirm === "delete";
    return (
      <div className="panel flex flex-wrap items-center gap-3 px-4 py-3" role="alertdialog" aria-label="Confirm">
        <p className="max-w-sm text-sm text-ink">
          {isDelete
            ? `Remove ${r.name}? Syltech stops managing it and its tunnel is closed. Customers on it won't be renewed.`
            : "Replace the tunnel key and password? The router disconnects until you paste the new script."}
        </p>
        <Button variant="ghost" className="h-9" onClick={() => setConfirm(null)}>Cancel</Button>
        <Button variant={isDelete ? "danger" : "primary"} className="h-9" loading={!!busy}
          onClick={() =>
            isDelete
              ? run("delete", async () => {
                  await api(`/routers/${r.id}`, { method: "DELETE" });
                  reload();
                  router.replace("/routers");
                })
              : run("rotate", async () => onChange(await api<RouterDetail>(`/routers/${r.id}/rotate-credentials`, { method: "POST" })))
          }>
          {isDelete ? "Remove router" : "Replace credentials"}
        </Button>
      </div>
    );
  }

  return (
    <div className="flex flex-wrap items-center gap-2">
      {err && <span className="text-sm text-led-red">{err}</span>}
      {canEdit && (
        <Button className="h-9" data-tour="router-edit" onClick={() => setEditing(true)}><Pencil size={15} /> Edit</Button>
      )}
      {editing && <EditRouter r={r} onClose={() => setEditing(false)} onSaved={(next) => onChange(next)} />}
      <Button variant="secondary" className="h-9" loading={busy === "check"}
        onClick={() => run("check", async () => { await api(`/routers/${r.id}/check`, { method: "POST" }); setTimeout(() => onChange(), 2500); })}>
        <RefreshCw size={15} /> Check now
      </Button>
      {canAdmin && (
        <>
          {r.enabled ? (
            <Button variant="secondary" className="h-9" title="For a router you no longer use. Doesn't turn it off." onClick={() => setConfirm("disable")}><Power size={15} /> Not in use</Button>
          ) : (
            <Button className="h-9" loading={busy === "enable"}
              onClick={() => run("enable", async () => onChange(await api<RouterDetail>(`/routers/${r.id}`, { method: "PATCH", body: { enabled: true } })))}>
              <Power size={15} /> Use it again
            </Button>
          )}
          <Button variant="secondary" className="h-9" onClick={() => setConfirm("rotate")}><KeyRound size={15} /> Replace credentials</Button>
          <Button variant="danger" className="h-9" onClick={() => setConfirm("delete")}><Trash2 size={15} /> Remove</Button>
        </>
      )}
    </div>
  );
}


/* =============================================================================================== */
/* Reliability: availability and outages from the downtime log                                     */
/* =============================================================================================== */

function RouterReliability({ id }: { id: string }) {
  const [days, setDays] = useState<"7" | "30" | "90">("30");
  const { data } = usePoll(() => api<Reliability>(`/routers/${id}/reliability?days=${days}`), 60_000, [id, days], `rel:${id}:${days}`);
  const facts: [string, string][] = data ? [
    ["Outages", String(data.outages)],
    ["Time down", data.down_s ? dur(data.down_s) : "none"],
    ["Longest", data.longest_s ? dur(data.longest_s) : "—"],
    ["Typical recovery", data.outages ? dur(data.mttr_s) : "—"],
  ] : [];
  return (
    <section className="panel px-5 py-5" aria-labelledby="rel-h">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <TileHead id="rel-h" title="Reliability" note="from recorded outages" />
        <Segmented label="Period" value={days} onChange={setDays} options={[{ value: "7", label: "7 d" }, { value: "30", label: "30 d" }, { value: "90", label: "90 d" }]} />
      </div>
      <div className="mt-4 grid gap-6 lg:grid-cols-[minmax(0,1fr)_minmax(0,1.4fr)_minmax(0,1fr)]">
        <div>
          <Readout value={pctText(data?.availability ?? null)} unit="available" />
          <dl className="mt-4 grid grid-cols-2 gap-x-4 gap-y-2 font-mono text-[0.72rem]">
            {facts.map(([k, v]) => (
              <div key={k} className="contents"><dt className="text-muted">{k}</dt><dd className="text-right text-ink">{v}</dd></div>
            ))}
          </dl>
        </div>
        <div>
          <p className="mb-2 font-mono text-[0.68rem] text-muted">DOWNTIME BY DAY</p>
          {data ? <DailyBars days={data.daily} /> : <div className="h-16 animate-pulse rounded bg-surface-2" />}
        </div>
        <div>
          <p className="mb-2 font-mono text-[0.68rem] text-muted">WHEN OUTAGES START</p>
          {data ? <HourBars hours={data.hours} /> : <div className="h-12 animate-pulse rounded bg-surface-2" />}
        </div>
      </div>
      <details className="mt-5 border-t border-line pt-4">
        <summary className="cursor-pointer list-none font-mono text-xs text-ink-2 hover:text-ink">DOWNTIME LOG</summary>
        <div className="mt-3"><IncidentLog routerId={id} showRouter={false} /></div>
      </details>
    </section>
  );
}

function RouterWifiPanel({ r }: { r: RouterDetail }) {
  const { isp } = useSession();
  const [cur, setCur] = useState(r);
  useEffect(() => setCur(r), [r]);
  return <RouterWifi r={cur} canEdit={isp?.access?.routers === "write"} onChange={(next) => { setCur(next); forget(`router:${r.id}`); }} />;
}

function RouterLocation({ r }: { r: RouterDetail }) {
  const { isp } = useSession();
  return (
    <LocationEditor routerId={r.id} site={r.site} lat={r.latitude ?? null} lng={r.longitude ?? null} reachKm={Number(r.reach_km ?? 3)}
      county={r.county} subcounty={r.subcounty} ward={r.ward}
      canEdit={isp?.access?.routers === "write"} onSaved={() => { forget("routers"); forget(`router:${r.id}`); }} />
  );
}
