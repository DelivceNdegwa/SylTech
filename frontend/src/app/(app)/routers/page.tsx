"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useState } from "react";
import { Pencil, Plus, Router as RouterIcon } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { FleetPanel } from "@/components/fleet-panel";
import { useVisibility, WhyHidden } from "@/components/listing-status";
import { Alert, cx, Led, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { dur } from "@/lib/analytics";
import { MODE_LABEL, type RouterPage, shortModel, STATUS_LABEL, STATUS_LED, statsOf, timeAgo, usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";

const AreaMap = dynamic(() => import("@/components/area-map").then((m) => m.AreaMap), {
  ssr: false, loading: () => <div className="panel grid h-[470px] place-items-center"><Spinner label="Loading the map" /></div>,
});

export default function RoutersPage() {
  const [county, setCounty] = useState("");
  const [ward, setWard] = useState("");
  const { isp } = useSession();
  const canEditRouters = isp?.access?.routers === "write";
  const { data: vis } = useVisibility();
  const { data, error } = usePoll(() => api<RouterPage>("/routers?page_size=100"), 8000, [], "routers");
  const limit = isp?.usage.routers.limit ?? null;
  const used = data?.total ?? isp?.usage.routers.used ?? 0;
  const atLimit = limit !== null && used >= limit;

  return (
    <>
      <PageHeader
        title="Routers"
        description={
          limit === null
            ? "Every MikroTik connected to Syltech through its own secure tunnel."
            : `Every MikroTik connected to Syltech through its own secure tunnel. ${used} of ${limit} allowed.`
        }
        actions={<>
          <DownloadCsv table="routers" className="h-10" />
          {atLimit ? (
            <span className="text-sm text-led-amber">Plan limit reached</span>
          ) : (
            <Link href="/routers/new"
              className="inline-flex h-10 items-center gap-2 rounded-lg bg-teal px-4 text-[0.9rem] font-semibold text-teal-ink hover:bg-teal-hover">
              <Plus size={17} /> Add a router
            </Link>
          )}
        </>}
      />

      {error instanceof ApiError && <div className="mb-4"><Alert>{error.message}</Alert></div>}

      {!data ? (
        <Spinner label="Loading routers" />
      ) : (
        <>
          {data.items.length > 0 && (
            <section data-tour="fleet" className="panel mb-1.5 p-1.5" aria-label="Fleet">
              <FleetPanel routers={data.items} height="h-[440px]" />
            </section>
          )}

          {data.items.length === 0 ? (
            <section className="panel px-6 py-12 text-center">
              <div className="mx-auto mb-4 flex size-12 items-center justify-center rounded-full bg-teal-soft text-teal">
                <RouterIcon size={22} />
              </div>
              <h2 className="text-lg font-semibold text-ink">Connect your first router</h2>
              <p className="mx-auto mt-1.5 max-w-md text-ink-2">
                You&rsquo;ll paste a short script into your MikroTik. It opens a secure tunnel to Syltech, and the
                router shows up on the map within seconds.
              </p>
              <Link href="/routers/new"
                className="mt-6 inline-flex h-10 items-center gap-2 rounded-lg bg-teal px-4 text-[0.9rem] font-semibold text-teal-ink hover:bg-teal-hover">
                <Plus size={17} /> Add a router
              </Link>
            </section>
          ) : (
            <section className="panel overflow-x-auto">
              <table className="w-full min-w-[1100px] text-left text-sm">
                <thead className="text-muted">
                  <tr className="border-b border-line">
                    <th scope="col" className="px-5 py-3 font-medium">Router</th>
                    <th scope="col" className="px-5 py-3 font-medium">Status</th>
                    <th scope="col" className="px-5 py-3 font-medium">Tunnel IP</th>
                    <th scope="col" className="px-5 py-3 font-medium">Device</th>
                    <th scope="col" className="px-5 py-3 font-medium">Clients</th>
                    <th scope="col" className="px-5 py-3 font-medium">New errors</th>
                    <th scope="col" className="px-5 py-3 font-medium">CPU</th>
                    <th scope="col" className="px-5 py-3 font-medium">Last seen</th>
                    <th scope="col" className="px-5 py-3 font-medium">Public map</th>
                    {canEditRouters && <th scope="col" className="px-5 py-3"><span className="sr-only">Actions</span></th>}
                  </tr>
                </thead>
                <tbody className="divide-y divide-line">
                  {data.items.filter((r) => (!county || r.county === county) && (!ward || r.ward === ward)).map((r) => (
                    <tr key={r.id} className="group transition-colors hover:bg-teal-soft/40">
                      <td className="px-5 py-3.5">
                        <Link href={`/routers/${r.id}`} className="font-medium text-ink after:absolute group-hover:text-teal">
                          {r.name}
                        </Link>
                        <div className="text-muted">{[r.site, MODE_LABEL[r.mode]].filter(Boolean).join(", ")}</div>
                      </td>
                      <td className="px-5 py-3.5">
                        {r.enabled ? (
                          <>
                            <Led color={STATUS_LED[r.status]} blink={r.status === "connecting"}>{STATUS_LABEL[r.status]}</Led>
                            {r.down_since && <div className="text-xs text-danger-ink">for {dur((Date.now() - new Date(r.down_since).getTime()) / 1000)}</div>}
                          </>
                        ) : <Led color="off">Switched off</Led>}
                      </td>
                      <td className="px-5 py-3.5 tabular-nums text-ink-2">{r.vpn_ip ?? r.host}</td>
                      <td className="px-5 py-3.5 text-ink-2">
                        {r.model || r.board_name ? (
                          <>
                            <div className="text-ink">{shortModel(r)}</div>
                            <div className="text-muted">RouterOS {r.ros_version.replace(/\s*\(.*\)/, "")}</div>
                          </>
                        ) : (
                          <span className="text-muted">Not connected yet</span>
                        )}
                      </td>
                      <td className="px-5 py-3.5 font-mono tabular-nums text-ink">{statsOf(r).clients.total}</td>
                      <td className={cx("px-5 py-3.5 font-mono tabular-nums", statsOf(r).errorsDelta ? "text-led-red" : "text-muted")}>{statsOf(r).errorsDelta}</td>
                      <td className="px-5 py-3.5">
                        {r.cpu_load === null ? <span className="text-muted">–</span> : <CpuBar value={r.cpu_load} />}
                      </td>
                      <td className="px-5 py-3.5 text-ink-2">{timeAgo(r.last_seen_at)}</td>
                      <td className="px-5 py-3.5">{(() => { const v = vis?.routers.find((x) => x.id === r.id); return !v ? <span className="text-muted">…</span>
                        : v.visible ? <Led color="green">Shown</Led> : (
                          <span className="flex flex-col items-start gap-0.5"><Led color="off">Hidden</Led>{vis && <WhyHidden reason={v.reason} vis={vis} />}</span>
                        ); })()}</td>
                      {canEditRouters && (
                        <td className="px-5 py-3.5 text-right">
                          <Link href={`/routers/${r.id}?edit=1`} className="inline-flex items-center gap-1.5 rounded-md border border-line-strong px-2.5 py-1 text-sm text-ink-2 hover:border-ink-2 hover:text-ink">
                            <Pencil size={14} aria-hidden /> Edit<span className="sr-only"> {r.name}</span>
                          </Link>
                        </td>
                      )}
                    </tr>
                  ))}
                </tbody>
              </table>
            </section>
          )}

          {data.items.length > 0 && (
            <div data-tour="routers-map" className="mt-1.5">
              <AreaMap endpoint="/routers/map" county={county} ward={ward} title="Your routers and customers on the map"
                onCounty={(c) => { setCounty(c); setWard(""); }} onWard={setWard} routerHref={(id) => `/routers/${id}`} />
              {(county || ward) && <p className="mt-2 text-sm text-ink-2">The table above shows only routers in {ward ? `${ward} ward` : `${county} County`}.{" "}
                <button className="underline underline-offset-2 hover:text-ink" onClick={() => { setCounty(""); setWard(""); }}>Show all</button></p>}
            </div>
          )}
        </>
      )}
    </>
  );
}

function CpuBar({ value }: { value: number }) {
  const tone = value >= 85 ? "bg-led-red" : value >= 60 ? "bg-led-amber" : "bg-teal";
  return (
    <div className="flex items-center gap-2.5">
      <div className="h-1.5 w-16 overflow-hidden rounded-full bg-line-strong">
        <div className={cx("h-full rounded-full", tone)} style={{ width: `${Math.max(value, 3)}%` }} />
      </div>
      <span className="tabular-nums text-ink-2">{value}%</span>
    </div>
  );
}
