"use client";

import Link from "next/link";
import { useSearchParams, useRouter } from "next/navigation";
import { Suspense, useState } from "react";

import { Bars, Ranked, Tile } from "@/components/bars";
import { Broadcasts } from "@/components/broadcasts";
import { cx, PageHeader, Segmented, Spinner } from "@/components/ui";
import { api } from "@/lib/api";
import { usePoll } from "@/lib/routers";

type Customers = {
  days: number;
  counts: { total: number; active: number; active_pppoe: number; active_hotspot: number; expiring_24h: number; expiring_3d: number; lapsed_7d: number; never: number; disabled: number; new: number };
  by_area: { name: string; pppoe: number; hotspot: number }[];
  packages: { name: string; n: number }[];
  new_daily: { date: string; n: number }[];
  buyers: number; repeat_buyers: number; repeat_rate: number | null;
};

export default function CustomersPage() {
  return <Suspense fallback={<Spinner />}><Customers /></Suspense>;
}

function Customers() {
  const q = useSearchParams();
  const router = useRouter();
  const tab = q.get("tab") === "broadcasts" ? "broadcasts" : "stats";
  return (
    <div className="flex flex-col gap-5">
      <PageHeader title="Customers" description="Who's paying, who's about to run out, where they are, and messages to them." />
      <div data-tour="cust-tabs" role="tablist" aria-label="Customers" className="flex gap-1 border-b border-line">
        {([["stats", "Statistics"], ["broadcasts", "Broadcasts"]] as const).map(([k, label]) => (
          <button key={k} role="tab" aria-selected={tab === k} onClick={() => router.replace(k === "stats" ? "/analytics/customers" : "/analytics/customers?tab=broadcasts")}
            className={cx("-mb-px border-b-2 px-4 py-2.5 text-sm transition-colors", tab === k ? "border-ink font-medium text-ink" : "border-transparent text-ink-2 hover:text-ink")}>
            {label}
          </button>
        ))}
      </div>
      {tab === "stats" ? <Statistics /> : <Broadcasts />}
    </div>
  );
}

/* ---- statistics ------------------------------------------------------------------------------------ */

function Statistics() {
  const [days, setDays] = useState<"7" | "30" | "90">("30");
  const { data: d } = usePoll(() => api<Customers>(`/analytics/customers?days=${days}`), 60_000, [days], `an-cust:${days}`);
  const c = d?.counts;
  return (
    <>
      <section data-tour="cust-summary" className="grid gap-1.5 sm:grid-cols-2 xl:grid-cols-4" aria-label="Summary">
        <Tile label="Paying right now" value={c ? String(c.active) : "…"} hint={c ? `${c.active_pppoe} home (PPPoE) · ${c.active_hotspot} hotspot` : " "} />
        <Tile label="Home customers running out (24 h)" value={c ? String(c.expiring_24h) : "…"} tone={c?.expiring_24h ? "amber" : undefined}
          hint={c ? <>{c.expiring_3d} within 3 days · <Link href="/subscribers?state=expiring" className="underline underline-offset-4">see who</Link></> : " "} />
        <Tile label="Lapsed this week" value={c ? String(c.lapsed_7d) : "…"} hint={<>Didn&rsquo;t renew · <Link href="/subscribers?state=expired" className="underline underline-offset-4">see who</Link></>} />
        <Tile label="Came back to buy again" value={d?.repeat_rate == null ? "—" : `${d.repeat_rate}%`} hint={d ? `${d.repeat_buyers} of ${d.buyers} buyers bought twice or more` : " "} />
      </section>

      <div className="flex justify-end">
        <Segmented label="Period" value={days} onChange={setDays} options={[{ value: "7", label: "7 days" }, { value: "30", label: "30 days" }, { value: "90", label: "90 days" }]} />
      </div>

      <div className="grid gap-1.5 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
        <section className="panel px-5 py-4">
          <h2 className="font-medium">Where customers are</h2>
          <p className="text-xs text-muted">Paying customers by the router that serves them. Hotspot customers can use any of your hotspots.</p>
          <div className="mt-3">
            <Ranked empty="No paying customers yet." rows={(d?.by_area ?? []).map((a) => ({ name: a.name, value: a.pppoe + a.hotspot,
              text: [a.pppoe && `${a.pppoe} home`, a.hotspot && `${a.hotspot} hotspot`].filter(Boolean).join(" · ") }))} />
          </div>
        </section>
        <section className="panel px-5 py-4">
          <h2 className="font-medium">What they&rsquo;re on</h2>
          <p className="text-xs text-muted">Paying customers by package.</p>
          <div className="mt-3"><Ranked empty="No paying customers yet." rows={(d?.packages ?? []).map((p) => ({ name: p.name, value: p.n, text: String(p.n) }))} /></div>
        </section>
      </div>

      <section className="panel px-5 py-4">
        <div className="flex flex-wrap items-baseline justify-between gap-2">
          <h2 className="font-medium">New customers by day</h2>
          <span className="text-xs text-muted">{c ? `${c.new} new · ${c.total} in total · ${c.never} never bought a package` : ""}</span>
        </div>
        <div className="mt-4">
          {d ? <Bars summary={`New customers per day, ${c?.new ?? 0} in total`} bars={d.new_daily.map((x) => ({ key: x.date, value: x.n, label: `${new Date(x.date).toLocaleDateString("en-KE", { day: "numeric", month: "short" })}: ${x.n} new` }))} />
            : <div className="h-[72px] animate-pulse rounded bg-surface-2" />}
        </div>
      </section>
    </>
  );
}

