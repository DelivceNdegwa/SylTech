"use client";

import Link from "next/link";
import { redirect } from "next/navigation";
import { useEffect, useMemo, useState } from "react";

import { FleetPanel } from "@/components/fleet-panel";
import { ListingStatus } from "@/components/listing-status";
import { ExpiringToday } from "@/components/expiring-today";
import { DownNow } from "@/components/reliability";
import type { Incident } from "@/lib/analytics";
import { RouterScene } from "@/components/three/router-scene";
import { Crops, Readout, TileHead, Ticks } from "@/components/telemetry";
import { cx, Led } from "@/components/ui";
import { api, bandLabel, money } from "@/lib/api";
import { type RouterPage, type RouterRow, shortModel, STATUS_LABEL, STATUS_LED, statsOf, timeAgo, usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";

export default function OverviewPage() {
  const { isp } = useSession();
  if (!isp) redirect("/login");
  return <Overview />;
}

function useClock() {
  const [now, setNow] = useState<Date | null>(null);
  useEffect(() => {
    setNow(new Date());
    const t = setInterval(() => setNow(new Date()), 30_000);
    return () => clearInterval(t);
  }, []);
  return now;
}

function memPct(r: RouterRow) {
  return r.memory_total && r.memory_free !== null ? Math.round(((r.memory_total - r.memory_free) / r.memory_total) * 100) : null;
}

function Overview() {
  const { isp } = useSession();
  const now = useClock();
  const { data } = usePoll(() => api<RouterPage>("/routers?page_size=100&enabled=true"), 8000, [], "routers");
  const { data: downNow } = usePoll(() => api<Incident[]>("/analytics/down-now"), 15_000, [], "down-now");
  const routers = useMemo(() => data?.items ?? [], [data]);
  const [focusId, setFocusId] = useState<string | null>(null);
  const [view, setView] = useState<"fleet" | "router" | null>(null);
  // Getting-started checklist: cheap reads, cached across pages
  const { data: pkgs } = usePoll(() => api<{ counts: { total: number } }>("/packages"), 60000, [], "packages-count");
  const { data: pay } = usePoll(() => api<{ gateway: "mpesa" | "kopokopo"; mpesa: { ready: boolean }; kopokopo: { ready: boolean } }>("/isp/payments"),
    120000, [], "payments-ready");
  if (!isp) return null;

  const focus = routers.find((r) => r.id === focusId) ?? routers.find((r) => r.status === "online") ?? routers[0] ?? null;
  const counts = data?.counts;
  const total = counts?.total ?? 0;
  const online = counts?.online ?? 0;
  const down = (counts?.offline ?? 0) + (counts?.error ?? 0);
  const live = routers.filter((r) => r.status === "online");
  const avgCpu = live.length ? Math.round(live.reduce((a, r) => a + (r.cpu_load ?? 0), 0) / live.length) : null;
  const mems = live.map(memPct).filter((m): m is number => m !== null);
  const avgMem = mems.length ? Math.round(mems.reduce((a, b) => a + b, 0) / mems.length) : null;

  const steps = [
    { title: "Connect a router", body: "Paste a script into your MikroTik", href: "/routers/new", done: total > 0 },
    { title: "Create internet packages", body: "Speeds, durations, prices", href: "/packages", done: (pkgs?.counts.total ?? 0) > 0 },
    { title: "Add subscribers", body: "PPPoE and hotspot", href: "/subscribers", done: isp.usage.subscribers.used > 0 },
    { title: "Connect payments", body: "M-Pesa or Kopo Kopo", href: "/settings/payments", done: !!pay && (pay.mpesa.ready || pay.kopokopo.ready) },
  ];
  const next = steps.findIndex((s) => !s.done);
  const summary = !data ? "Reading network…" : total === 0 ? "No routers connected" : down ? `${down} router${down === 1 ? "" : "s"} down` : "All systems nominal";

  return (
    <div className="flex flex-col gap-1.5">
      <DownNow items={downNow} />
      <ListingStatus />
      {/* status bar */}
      <div className="flex flex-wrap items-center justify-between gap-3 px-1 pb-3">
        <h1 className="font-mono text-[0.95rem] font-medium tracking-tight text-ink">
          {isp.name.toUpperCase()} <span className="text-muted">/</span> Network overview
        </h1>
        <div className="flex flex-wrap items-center gap-x-5 gap-y-1 font-mono text-xs text-muted">
          {now && <span>{now.toLocaleString("en-KE", { timeZone: "Africa/Nairobi", day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit" })} EAT</span>}
          <Led color={!data || total === 0 ? "off" : down ? "red" : "green"}>
            <span className="font-mono text-xs text-ink-2">{summary}</span>
          </Led>
        </div>
      </div>

      <div className="grid gap-1.5 xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
        {/* hero: the 3D router */}
        <section data-tour="network" className="panel flex flex-col xl:row-span-2" aria-label="Network">
          {(() => {
            const mode = view ?? (routers.length > 1 ? "fleet" : "router");
            const fs = focus ? statsOf(focus) : null;
            return (
              <div className="dark-island relative min-h-[380px] flex-1 overflow-hidden rounded-t-[6px] bg-[radial-gradient(ellipse_at_50%_62%,#292929_0%,#0b0b0b_62%)] sm:min-h-[440px]">
                {routers.length > 1 && (
                  <div className="absolute bottom-5 right-6 z-10 flex rounded-[5px] border border-line-strong bg-black/70 p-0.5 font-mono text-[0.7rem]" role="tablist" aria-label="View">
                    {(["fleet", "router"] as const).map((m) => (
                      <button key={m} role="tab" aria-selected={mode === m} onClick={() => setView(m)}
                        className={cx("rounded-[4px] px-3 py-1", mode === m ? "bg-ink text-page" : "text-ink-2 hover:text-ink")}>
                        {m === "fleet" ? `Fleet · ${routers.length}` : "Router"}
                      </button>
                    ))}
                  </div>
                )}
                {mode === "fleet" && routers.length > 0 ? (
                  <div className="absolute inset-0"><FleetPanel routers={routers} height="h-full" /></div>
                ) : (
                  <>
                    <RouterScene
                      className="absolute inset-0"
                      status={focus?.status ?? "pending"}
                      ports={fs?.ports ?? []}
                      clients={fs?.clients}
                      connections={fs?.connections}
                      throughputBps={fs ? fs.rxBps + fs.txBps : 0}
                      label={focus ? `${focus.name}: ${STATUS_LABEL[focus.status]}, ${fs?.clients.total ?? 0} clients` : "No router connected yet"}
                    />
                    <Crops />
                    <div className="pointer-events-none absolute left-11 top-6 font-mono text-[0.7rem] leading-[1.75] text-ink-2">
                      <h2 id="hero-h" className="font-mono text-[0.7rem] font-normal tracking-normal text-ink-2">
                        UNIT {focus ? (focus.identity || focus.name).toUpperCase() : "—"}
                      </h2>
                      <div>MODEL {focus ? shortModel(focus) || "—" : "—"}</div>
                      <div>ROS {focus?.ros_version.replace(/\s*\(.*\)/, "") || "—"}</div>
                    </div>
                    <div className="pointer-events-none absolute right-11 top-6 text-right font-mono text-[0.7rem] leading-[1.75] text-ink-2">
                      <div>CLIENTS {fs?.clients.total ?? "—"}</div>
                      <div>CONNECTIONS {fs ? fs.connections.toLocaleString() : "—"}</div>
                      <div className={fs?.errorsDelta ? "text-led-red" : undefined}>NEW ERRORS {fs?.errorsDelta ?? "—"}</div>
                    </div>
                    {focus ? (
                      <div className="absolute bottom-6 left-11 flex flex-wrap gap-1.5">
                        {routers.slice(0, 6).map((r) => (
                          <button key={r.id} onClick={() => setFocusId(r.id)} aria-pressed={r.id === focus.id}
                            className={cx("flex items-center gap-2 rounded-[4px] border px-2.5 py-1 font-mono text-[0.7rem] transition-colors",
                              r.id === focus.id ? "border-ink bg-ink text-page" : "border-line-strong bg-black/60 text-ink-2 hover:text-ink")}>
                            <span className={cx("size-1.5 rounded-full", { green: "bg-led-green", amber: "bg-led-amber", red: "bg-led-red", off: "bg-led-off" }[STATUS_LED[r.status]])} />
                            {r.name}
                          </button>
                        ))}
                      </div>
                    ) : (
                      data && (
                        <div className="absolute inset-x-0 bottom-8 flex justify-center">
                          <Link href="/routers/new" className="rounded-[4px] bg-ink px-4 py-2 text-sm font-semibold text-page hover:bg-teal-hover">
                            Connect your first router
                          </Link>
                        </div>
                      )
                    )}
                  </>
                )}
              </div>
            );
          })()}
          <div className="border-t border-line px-5 py-5">
            <TileHead title="Subscribers" note="active, as billed" />
            <div className="mt-2"><Readout value={isp.billing.subscribers.toLocaleString()} unit="active" size="xl" /></div>
            <dl className="mt-3 flex flex-col gap-1.5 text-sm">
              {(["pppoe", "hotspot"] as const).map((k) => {
                const part = isp.billing[k];
                return (
                  <div key={k} className="flex items-baseline justify-between gap-3">
                    <dt className="text-ink-2">{k === "pppoe" ? "PPPoE" : "Hotspot"} <span className="font-mono text-ink">{part.subscribers.toLocaleString()}</span>
                      {part.band && <span className="text-muted"> · band {bandLabel(part.band)}</span>}</dt>
                    <dd className="font-mono text-ink-2">{money(part.fee, isp.billing.currency)}</dd>
                  </div>
                );
              })}
            </dl>
            <div className="mt-4 flex items-baseline justify-between gap-3 border-t border-line pt-3">
              <span className="label-mono">Your Syltech fee</span>
              <span className="font-mono text-sm text-ink">
                {`${money(isp.billing.monthly_fee, isp.billing.currency)} / month`}
              </span>
            </div>
          </div>
        </section>

        {/* fleet health */}
        <section className="panel px-5 py-5" aria-labelledby="fleet-h">
          <TileHead id="fleet-h" title="Fleet health" note="live · every minute" />
          <div className="mt-3"><Readout value={`${online}/${total}`} unit="routers online" size="lg" /></div>
          <dl className="mt-5 grid grid-cols-3 gap-3 border-t border-line pt-4">
            <div><dt className="label-mono">avg CPU</dt><dd className="readout mt-1 text-xl text-ink">{avgCpu === null ? "—" : `${avgCpu}%`}</dd></div>
            <div><dt className="label-mono">avg memory</dt><dd className="readout mt-1 text-xl text-ink">{avgMem === null ? "—" : `${avgMem}%`}</dd></div>
            <div><dt className="label-mono">down</dt><dd className={cx("readout mt-1 text-xl", down ? "text-led-red" : "text-ink")}>{down}</dd></div>
          </dl>
          {live.length > 0 && (
            <div className="mt-5 space-y-2.5">
              {live.slice(0, 4).map((r) => (
                <div key={r.id} className="grid grid-cols-[1fr_auto] items-center gap-3">
                  <div>
                    <div className="flex justify-between font-mono text-[0.7rem] text-ink-2"><span>{r.name}</span><span>CPU {r.cpu_load ?? 0}%</span></div>
                    <Ticks className="mt-1 h-2" count={30} value={r.cpu_load ?? 0} max={100} />
                  </div>
                </div>
              ))}
            </div>
          )}
        </section>

        {/* tunnels */}
        <section className="panel px-5 py-5" aria-labelledby="tun-h">
          <TileHead id="tun-h" title="Tunnels" note="WireGuard" />
          {routers.length === 0 ? (
            <p className="mt-4 font-mono text-xs text-muted">No tunnels yet.</p>
          ) : (
            <ul className="mt-2 divide-y divide-line">
              {routers.slice(0, 6).map((r) => (
                <li key={r.id}>
                  <Link href={`/routers/${r.id}`} className="flex items-center justify-between gap-3 py-2.5 font-mono text-[0.8rem] hover:text-ink">
                    <Led color={STATUS_LED[r.status]} blink={r.status === "connecting"}><span className="font-mono text-[0.8rem] text-ink">{r.name}</span></Led>
                    <span className="text-muted">{r.vpn_ip} · {r.status === "online" ? timeAgo(r.last_handshake_at) : STATUS_LABEL[r.status].toLowerCase()}</span>
                  </Link>
                </li>
              ))}
            </ul>
          )}
          <div className="mt-4 border-t border-line pt-4">
            <div className="flex justify-between font-mono text-[0.7rem] text-muted">
              <span>Router slots</span><span>{total} / {isp.usage.routers.limit ?? "∞"}</span>
            </div>
            {isp.usage.routers.limit === null ? (
              <p className="mt-1 font-mono text-[0.7rem] text-ink-2">Unlimited on your plan</p>
            ) : (
              <Ticks className="mt-1.5 h-2" count={30} value={total} max={isp.usage.routers.limit} />
            )}
          </div>
        </section>
      </div>

      <ExpiringToday />

      {/* setup sequence */}
      <ol data-tour="setup" className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" aria-label="Setup steps">
        {steps.map((s, i) => {
          const cur = i === next;
          return (
            <li key={s.title}>
              <Link href={s.href}
                className={cx("block h-full rounded-[6px] border px-4 py-4 transition-colors",
                  cur ? "border-ink bg-ink text-page" : "border-line bg-surface hover:border-line-strong")}>
                <span className={cx("font-mono text-xs", cur ? "text-muted" : "text-muted")}>{String(i + 1).padStart(2, "0")}</span>
                <span className={cx("mt-1.5 block font-medium", s.done ? "text-muted line-through" : cur ? "text-page" : "text-ink")}>
                  {s.title}{s.done && <span className="sr-only"> (done)</span>}
                </span>
                <span className={cx("mt-0.5 block font-mono text-xs", cur ? "text-muted" : "text-muted")}>{s.done ? "Done" : s.body}</span>
              </Link>
            </li>
          );
        })}
      </ol>
    </div>
  );
}
