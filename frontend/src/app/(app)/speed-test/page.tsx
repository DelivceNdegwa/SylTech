"use client";

import { useEffect, useState } from "react";
import { Search } from "lucide-react";

import { hotspotSignIn } from "@/components/customer/wifi-steps";
import { SpeedResult, SpeedTestRunner } from "@/components/speed-test-runner";
import { Alert, Button, cx, PageHeader, Segmented, SelectField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import type { Bandwidth, PackageList } from "@/lib/packages";
import { forget, usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { mbps, type Measured, type SpeedTestOut } from "@/lib/speedtest";
import { displayName, type SubscriberPage } from "@/lib/subscribers";

type Target = "customer" | "package" | "profile";

export default function SpeedTestPage() {
  const { isp } = useSession();
  const [target, setTarget] = useState<Target>("customer");
  const [customer, setCustomer] = useState<{ id: string; name: string; kind: string } | null>(null);
  const [packageId, setPackageId] = useState("");
  const [bandwidthId, setBandwidthId] = useState("");
  const [kind, setKind] = useState<"" | "pppoe" | "hotspot">("");
  const [login, setLogin] = useState<SpeedTestOut | null>(null); // the package test login, once made
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const { data: pkgs } = usePoll(() => api<PackageList>("/packages"), 120_000, [], "packages-all");
  const { data: bws } = usePoll(() => api<Bandwidth[]>("/bandwidths"), 120_000, [], "bandwidths");
  const [round, setRound] = useState(0); // bumped when a test finishes, so Recent tests shows it
  const { data: history } = usePoll(() => api<{ items: SpeedTestOut[] }>("/analytics/live/speed-tests"), 60_000, [round], `speed-tests:${round}`);
  const tested = () => { forget("speed-tests"); setRound((n) => n + 1); };

  useEffect(() => { // from the Live monitor or a customer page: ?customer=<id>
    const id = new URLSearchParams(window.location.search).get("customer");
    if (id) api<{ id: string; full_name: string; username: string; mac_address: string; kind: string }>(`/subscribers/${id}`)
      .then((s) => setCustomer({ id: s.id, name: displayName(s), kind: s.kind })).catch(() => {});
  }, []);
  useEffect(() => { setLogin(null); setErr(""); }, [target, packageId, bandwidthId, kind]);

  const pick = (pkgs?.items ?? []).find((p) => p.id === packageId);
  const bw = (bws ?? []).find((b) => b.id === bandwidthId);
  const bwKinds = Array.from(new Set((pkgs?.items ?? []).filter((p) => p.bandwidth.id === bandwidthId).map((p) => p.kind)));

  const submit = (id: number, m: Measured) => api<SpeedTestOut>(`/analytics/live/speed-tests/${id}/result`, { method: "POST", body: m });
  const refresh = (id: number) => api<SpeedTestOut>(`/analytics/live/speed-tests/${id}`);

  async function makeLogin() {
    setBusy(true); setErr("");
    try {
      setLogin(await api<SpeedTestOut>("/analytics/live/speed-tests", { method: "POST", body: target === "package"
        ? { target: "package", package_id: packageId } : { target: "profile", bandwidth_id: bandwidthId, kind: kind || bwKinds[0] || null } }));
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't make the test login."); } finally { setBusy(false); }
  }

  return (
    <>
      <PageHeader title="Speed test" description="Test a customer's connection, a package or a speed profile. The test runs on this device against Cloudflare's nearest server, like fast.com, while Syltech watches the login's speed on the router." />
      <div className="grid gap-6 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
        <section className="panel flex flex-col gap-5 px-5 py-5" data-tour="speed-target">
          <Segmented label="Test" value={target} onChange={setTarget}
            options={[{ value: "customer", label: "A customer" }, { value: "package", label: "A package" }, { value: "profile", label: "A speed profile" }]} />

          {target === "customer" && (
            <>
              <CustomerPicker value={customer} onPick={setCustomer} />
              <p className="text-sm text-ink-2">Run it on a device on the customer&rsquo;s connection: their Wi-Fi, or behind their PPPoE router. Customers can also test themselves from their account page.</p>
              {customer && <SpeedTestRunner key={customer.id} label={`Test ${customer.name}`}
                start={() => api<SpeedTestOut>("/analytics/live/speed-tests", { method: "POST", body: { target: "customer", subscriber_id: customer.id } })}
                submit={submit} refresh={refresh} onDone={tested} />}
            </>
          )}

          {target !== "customer" && (
            <>
              {target === "package" ? (
                <SelectField label="Package" value={packageId} onChange={(e) => setPackageId(e.target.value)}>
                  <option value="">Choose a package</option>
                  {(pkgs?.items ?? []).map((p) => <option key={p.id} value={p.id}>{p.name} · {p.kind === "pppoe" ? "PPPoE" : "Hotspot"} · {mbps(p.bandwidth.download_kbps)}</option>)}
                </SelectField>
              ) : (
                <div className="grid gap-4 sm:grid-cols-2">
                  <SelectField label="Speed profile" value={bandwidthId} onChange={(e) => setBandwidthId(e.target.value)}>
                    <option value="">Choose a speed profile</option>
                    {(bws ?? []).map((b) => <option key={b.id} value={b.id}>{b.name} · {mbps(b.download_kbps)}{b.burst_download_kbps ? ` (burst ${mbps(b.burst_download_kbps)})` : ""}</option>)}
                  </SelectField>
                  {bwKinds.length > 1 && (
                    <SelectField label="Test as" value={kind || bwKinds[0]} onChange={(e) => setKind(e.target.value as "pppoe" | "hotspot")}>
                      <option value="hotspot">Hotspot</option><option value="pppoe">PPPoE</option>
                    </SelectField>
                  )}
                </div>
              )}
              {(pick || bw) && (
                <p className="text-sm text-ink-2">
                  Promises {mbps((pick?.bandwidth ?? bw)!.download_kbps)} down, {mbps((pick?.bandwidth ?? bw)!.upload_kbps)} up
                  {(pick?.bandwidth ?? bw)!.burst_download_kbps ? `, bursting to ${mbps((pick?.bandwidth ?? bw)!.burst_download_kbps)} for the first moments` : ""}.
                  Syltech adds a test login with exactly this package on your routers for 30 minutes; it isn&rsquo;t a customer and never shows in lists or billing.
                </p>
              )}
              {err && <Alert>{err}</Alert>}
              {!login ? (
                <Button className="self-start" loading={busy} disabled={target === "package" ? !packageId : !bandwidthId} onClick={makeLogin}>Make a test login</Button>
              ) : (
                <div className="flex flex-col gap-4">
                  <div className="rounded-lg bg-page px-4 py-3 text-sm text-ink-2">
                    {login.kind === "hotspot" ? (
                      <>
                        <p>1. Connect this device to your Wi-Fi.</p>
                        <p className="mt-1">2. Sign in with the test login <span className="font-mono text-ink">{login.login}</span> (the password is the same).{" "}
                          <a className="text-ink underline underline-offset-4" href={hotspotSignIn(isp?.slug ?? "", login.login)} target="_blank" rel="noreferrer">Sign in now</a></p>
                        <p className="mt-1">3. Come back here and start the test.</p>
                      </>
                    ) : (
                      <>
                        <p>1. On a PPPoE router or modem connected to your network, set the PPPoE login to:</p>
                        <p className="mt-1 font-mono text-ink">user {login.login} · password {login.password}</p>
                        <p className="mt-1">2. From a device behind it, open this page and start the test.</p>
                      </>
                    )}
                    <p className="mt-2 text-xs text-muted">The test login is removed after {login.valid_minutes ?? 30} minutes.</p>
                  </div>
                  <SpeedTestRunner start={() => api<SpeedTestOut>(`/analytics/live/speed-tests/${login.id}/run`, { method: "POST" })} submit={submit} refresh={refresh} onDone={tested} />
                </div>
              )}
            </>
          )}
        </section>

        <section className="flex flex-col gap-3" data-tour="speed-history">
          <h2 className="font-medium text-ink">Recent tests</h2>
          {!history ? null : history.items.length === 0 ? <p className="text-sm text-ink-2">No tests yet.</p>
            : history.items.slice(0, 8).map((t) => <SpeedResult key={t.id} t={t} />)}
        </section>
      </div>
    </>
  );
}

function CustomerPicker({ value, onPick }: { value: { id: string; name: string } | null; onPick: (c: { id: string; name: string; kind: string }) => void }) {
  const [q, setQ] = useState("");
  const [found, setFound] = useState<SubscriberPage["items"]>([]);
  useEffect(() => {
    if (q.trim().length < 2) { setFound([]); return; }
    const t = setTimeout(() => api<SubscriberPage>(`/subscribers?q=${encodeURIComponent(q.trim())}&page_size=8`).then((d) => setFound(d.items)).catch(() => {}), 250);
    return () => clearTimeout(t);
  }, [q]);
  return (
    <div>
      <label className="relative block">
        <span className="sr-only">Find a customer</span>
        <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" />
        <input value={q} onChange={(e) => setQ(e.target.value)} placeholder={value ? `Testing ${value.name}. Search for someone else` : "Find a customer: name, login or phone"}
          className="h-10 w-full rounded-lg border border-line-strong bg-page pl-9 pr-3 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none" />
      </label>
      {found.length > 0 && (
        <ul className="mt-1 divide-y divide-line rounded-lg border border-line">
          {found.map((s) => (
            <li key={s.id}>
              <button onClick={() => { onPick({ id: s.id, name: displayName(s), kind: s.kind }); setQ(""); setFound([]); }}
                className={cx("flex w-full justify-between gap-3 px-3 py-2 text-left text-sm hover:bg-surface-2", value?.id === s.id && "bg-surface-2")}>
                <span className="text-ink">{displayName(s)} <span className="font-mono text-xs text-muted">{s.username}</span></span>
                <span className="text-xs text-muted">{s.kind === "pppoe" ? "PPPoE" : "Hotspot"}{s.package ? ` · ${s.package.name}` : ""}</span>
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
