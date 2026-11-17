"use client";

import Link from "next/link";
import { redirect } from "next/navigation";
import { useEffect, useState } from "react";

import { Sparkline } from "@/components/sparkline";
import { Readout, TileHead } from "@/components/telemetry";
import { Alert, Led, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError, bandLabel, feeText, money, type PlatformStats } from "@/lib/api";
import { useSession } from "@/lib/session";

export default function PlatformOverviewPage() {
  const { user } = useSession();
  if (!user.is_platform_admin) redirect("/overview");
  return <Inner />;
}

function Inner() {
  const [s, setS] = useState<PlatformStats | null>(null);
  const [error, setError] = useState("");
  const [county, setCounty] = useState("");
  const [counties, setCounties] = useState<NonNullable<PlatformStats["counties"]>>([]);

  useEffect(() => {
    let alive = true;
    const load = () =>
      api<PlatformStats>(`/platform/stats${county ? `?county=${encodeURIComponent(county)}` : ""}`)
        .then((d) => alive && (setS(d), setError(""), !county && d.counties && setCounties(d.counties)))
        .catch((e) => alive && setError(e instanceof ApiError ? e.message : "Couldn't load statistics."));
    load();
    const t = setInterval(load, 30_000);
    return () => {
      alive = false;
      clearInterval(t);
    };
  }, [county]);

  if (!s) return error ? <Alert>{error}</Alert> : <Spinner label="Loading platform statistics" />;

  const signups = s.signups_30d.reduce((a, b) => a + b, 0);
  const maxBand = Math.max(1, ...s.by_band.pppoe.map((b) => b.isps), ...s.by_band.hotspot.map((b) => b.isps));

  return (
    <>
      <PageHeader title="Platform overview"
        description={county ? `ISPs with a router in ${county} County, and those routers. Updates every 30 seconds.` : "Every ISP on Syltech at a glance. Updates every 30 seconds."}
        actions={counties.length > 0 && (
          <label className="flex items-center gap-2 text-sm text-ink-2">Region
            <select value={county} onChange={(e) => setCounty(e.target.value)} data-tour="p-region"
              className="h-9 rounded-md border border-line-strong bg-page px-2 text-sm text-ink">
              <option value="">All of Kenya</option>
              {counties.map((c) => <option key={c.name} value={c.name}>{c.name} ({c.isps_active} of {c.isps} active)</option>)}
            </select>
          </label>
        )} />
      {error && <div className="mb-4"><Alert tone="amber">{error} Showing the last figures.</Alert></div>}

      <div className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4">
        <section className="panel px-5 py-5">
          <TileHead title="Monthly revenue" note="active ISPs, by tariff" />
          <div className="mt-3"><Readout value={money(s.monthly_revenue, s.currency)} size="md" /></div>
          <p className="mt-2 text-sm text-muted">What Syltech bills this month at today&rsquo;s subscriber counts.</p>
        </section>
        <section className="panel px-5 py-5">
          <TileHead title="ISPs" note={`${s.isps_total} total`} />
          <div className="mt-3"><Readout value={s.isps_active} unit="active" size="lg" /></div>
          <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-sm">
            <Led color={s.isps_expired ? "amber" : "off"}>{s.isps_expired} need renewal</Led>
            <Led color={s.isps_suspended ? "red" : "off"}>{s.isps_suspended} suspended</Led>
          </div>
        </section>
        <section className="panel px-5 py-5">
          <TileHead title="Subscribers" note="across all ISPs" />
          <div className="mt-3"><Readout value={s.subscribers_total.toLocaleString()} size="lg" /></div>
          <p className="mt-2 text-sm text-muted">The number Syltech is paid on.</p>
        </section>
        <section className="panel px-5 py-5">
          <TileHead title="Routers" note={`${s.routers_total} connected`} />
          <div className="mt-3"><Readout value={s.routers_online} unit="online" size="lg" /></div>
          <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-sm">
            <Led color={s.routers_down ? "red" : "off"}>{s.routers_down} down</Led>
            <Led color={s.routers_waiting ? "amber" : "off"}>{s.routers_waiting} waiting</Led>
          </div>
        </section>
      </div>

      <div className="mt-1.5 grid gap-1.5 xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
        <section className="panel px-5 py-5">
          <TileHead title="New ISPs" note={`${signups} in the last 30 days`} />
          <Sparkline className="mt-4" values={s.signups_30d} height={90} label="ISP sign-ups per day, last 30 days" />
          <div className="mt-1 flex justify-between label-mono"><span>30 days ago</span><span>today</span></div>
        </section>
        <section className="panel px-5 py-5">
          <TileHead title="ISPs by tariff band" note={<Link href="/platform/tariff" className="hover:text-ink">edit tariff →</Link>} />
          {(["pppoe", "hotspot"] as const).map((k) => (
            <div key={k} className="mt-4">
              <p className="label-mono">{k === "pppoe" ? "PPPoE customers" : "Hotspot users"}</p>
              {s.by_band[k].length === 0 ? (
                <p className="mt-2 text-sm text-muted">No tariff yet. <Link href="/platform/tariff" className="text-ink underline">Set one up</Link>.</p>
              ) : (
                <ul className="mt-2 flex flex-col gap-3">
                  {s.by_band[k].map((b) => (
                    <li key={b.start}>
                      <div className="flex items-baseline justify-between gap-3 text-sm">
                        <span className="font-mono text-ink">{bandLabel(b)}</span>
                        <span className="font-mono text-ink-2">{feeText(b, s.currency)} · {b.isps} ISP{b.isps === 1 ? "" : "s"}</span>
                      </div>
                      <div className="mt-1.5 h-1.5 rounded-full bg-line">
                        <div className="h-full rounded-full bg-ink" style={{ width: `${(b.isps / maxBand) * 100}%` }} />
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </div>
          ))}
        </section>
      </div>

      <section className="panel mt-1.5 overflow-x-auto">
        <div className="px-5 pt-5"><TileHead title="Top ISPs" note={<Link href="/platform/isps" className="hover:text-ink">all ISPs →</Link>} /></div>
        <table className="mt-3 w-full min-w-[520px] text-left text-sm">
          <thead className="label-mono">
            <tr className="border-b border-line">
              <th scope="col" className="px-5 py-2.5 font-normal">ISP</th>
              <th scope="col" className="px-5 py-2.5 text-right font-normal">Subscribers</th>
              <th scope="col" className="px-5 py-2.5 text-right font-normal">Routers</th>
              <th scope="col" className="px-5 py-2.5 text-right font-normal">Monthly fee</th>
            </tr>
          </thead>
          <tbody>
            {s.top_isps.length === 0 && (
              <tr><td colSpan={4} className="px-5 py-6 text-muted">No active ISPs yet.</td></tr>
            )}
            {s.top_isps.map((i) => (
              <tr key={i.id} className="border-b border-line last:border-0">
                <td className="px-5 py-3 text-ink">{i.name}</td>
                <td className="px-5 py-3 text-right font-mono">{i.subscribers.toLocaleString()}</td>
                <td className="px-5 py-3 text-right font-mono">{i.routers}</td>
                <td className="px-5 py-3 text-right font-mono text-ink">{money(i.monthly_fee, s.currency)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </>
  );
}
