"use client";

import Link from "next/link";
import { useState } from "react";
import { Package as PackageIcon, Pencil, Plus, Trash2 } from "lucide-react";

import { DownloadCsv } from "@/components/download-csv";
import { SpeedsPanel } from "@/components/speeds-panel";
import { SyncStrip } from "@/components/sync-strip";
import { Alert, Button, cx, EmptyState, Led, PageHeader, Spinner } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { dataLimit, type Kind, type Package, type PackageList, speed, validity } from "@/lib/packages";
import { forget, usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";

type Tab = Kind | "speeds";
const TABS: { value: Tab; label: string }[] = [
  { value: "hotspot", label: "Hotspot" },
  { value: "pppoe", label: "PPPoE" },
  { value: "speeds", label: "Speeds" },
];

export default function PackagesPage() {
  const { isp } = useSession();
  const canEdit = ["owner", "admin"].includes(isp?.role ?? "");
  const [tab, setTab] = useState<Tab>("hotspot");
  const { data, error, refresh } = usePoll(() => api<PackageList>("/packages"), 30000, [], "packages");

  const kind = tab === "speeds" ? null : tab;
  const items = data?.items.filter((p) => p.kind === kind) ?? [];

  return (
    <>
      <PageHeader
        title="Packages"
        description="What you sell: a speed, a price and how long it lasts. Syltech puts each package on your routers as a profile."
        actions={<>
          <DownloadCsv table="packages" className="h-10" />
          {canEdit && kind ? (
            <Link href={`/packages/new?kind=${kind}`}
              className="inline-flex h-10 items-center gap-2 rounded-lg bg-teal px-4 text-[0.9rem] font-semibold text-teal-ink hover:bg-teal-hover">
              <Plus size={17} /> New {kind === "hotspot" ? "hotspot" : "PPPoE"} package
            </Link>
          ) : null}
        </>}
      />

      <SyncStrip />

      <div role="tablist" aria-label="Package type" className="mb-4 flex gap-1 border-b border-line">
        {TABS.map((t) => {
          const count = t.value === "speeds" ? null : data?.counts[t.value];
          return (
            <button key={t.value} data-tour={`tab-${t.value}`} role="tab" aria-selected={tab === t.value} onClick={() => setTab(t.value)}
              className={cx("-mb-px border-b-2 px-4 py-2.5 text-sm transition-colors",
                tab === t.value ? "border-ink font-medium text-ink" : "border-transparent text-ink-2 hover:text-ink")}>
              {t.label}
              {count != null && <span className="ml-2 font-mono text-xs text-muted">{count}</span>}
            </button>
          );
        })}
      </div>

      {error instanceof ApiError && <div className="mb-4"><Alert>{error.message}</Alert></div>}

      {tab === "speeds" ? (
        <SpeedsPanel canEdit={canEdit} onChanged={() => { forget("packages"); refresh(); }} />
      ) : !data ? (
        <Spinner label="Loading packages" />
      ) : items.length === 0 ? (
        <EmptyState
          icon={<PackageIcon size={22} />}
          title={kind === "hotspot" ? "No hotspot packages yet" : "No PPPoE packages yet"}
          body={kind === "hotspot"
            ? "Hotspot packages are what Wi-Fi customers buy, like 1 hour for KES 10 or a day for KES 50."
            : "PPPoE packages are monthly home and business plans, like 5 Mbps for KES 1,500 a month."}
          action={canEdit ? (
            <Link href={`/packages/new?kind=${kind}`}
              className="inline-flex h-10 items-center gap-2 rounded-lg bg-teal px-4 text-[0.9rem] font-semibold text-teal-ink hover:bg-teal-hover">
              <Plus size={17} /> Create one
            </Link>
          ) : undefined}
        />
      ) : (
        <PackageTable items={items} kind={kind!} canEdit={canEdit} onChanged={refresh} />
      )}
    </>
  );
}

function PackageTable({ items, kind, canEdit, onChanged }: { items: Package[]; kind: Kind; canEdit: boolean; onChanged: () => void }) {
  const [busy, setBusy] = useState<string | null>(null);
  const [err, setErr] = useState("");
  const [asking, setAsking] = useState<string | null>(null);

  async function remove(p: Package) {
    setBusy(p.id);
    setErr("");
    try {
      await api(`/packages/${p.id}`, { method: "DELETE" });
      setAsking(null);
      forget("packages");
      onChanged();
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
      setAsking(null);
    } finally {
      setBusy(null);
    }
  }

  const actions = (p: Package) => canEdit && (asking === p.id ? (
    <div className="flex items-center justify-end gap-1.5 whitespace-nowrap text-sm">
      <span className="text-ink-2">Delete “{p.name}”?</span>
      <Button variant="danger" className="h-8 px-3" loading={busy === p.id} onClick={() => remove(p)}>Delete</Button>
      <Button variant="ghost" className="h-8 px-2" onClick={() => setAsking(null)}>Keep</Button>
    </div>
  ) : (
    <div className="flex justify-end gap-1">
      <Link href={`/packages/${p.id}`} title="Edit" aria-label={`Edit ${p.name}`}
        className="grid size-8 place-items-center rounded-md border border-line-strong text-ink-2 hover:text-ink"><Pencil size={15} /></Link>
      <button type="button" onClick={() => setAsking(p.id)} title="Delete" aria-label={`Delete ${p.name}`}
        className="grid size-8 place-items-center rounded-md border border-line-strong text-ink-2 hover:border-danger-ink hover:text-danger-ink"><Trash2 size={15} /></button>
    </div>
  ));

  async function toggle(p: Package) {
    setBusy(p.id);
    setErr("");
    try {
      await api(`/packages/${p.id}`, { method: "PATCH", body: { is_active: !p.is_active } });
      onChanged();
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(null);
    }
  }

  return (
    <>
      {err && <div className="mb-3"><Alert>{err}</Alert></div>}
      {/* Phones: one card per package */}
      <ul data-tour="package-list" className="flex flex-col gap-2 sm:hidden">
        {items.map((p) => (
          <li key={p.id} className={cx("panel", !p.is_active && "opacity-60")}>
            <Link href={`/packages/${p.id}`} className="block px-4 pb-2 pt-4">
              <div className="flex items-baseline justify-between gap-3">
                <span className="font-medium text-ink">{p.name}</span>
                <span className="font-mono tabular-nums text-ink">{money(p.price, p.currency)}</span>
              </div>
              <p className="mt-1 text-sm text-ink-2">
                {validity(p)} · {speed(p.bandwidth.download_kbps)} / {speed(p.bandwidth.upload_kbps)}
                {kind === "hotspot" && ` · ${p.shared_users ? `${p.shared_users} device${p.shared_users === 1 ? "" : "s"}` : "any number of devices"} · ${dataLimit(p.data_limit_mb)}`}
              </p>
            </Link>
            <div className="flex items-center justify-between gap-2 border-t border-line px-2 py-1">
              {canEdit ? (
                <Button variant="ghost" className="h-8 px-2" loading={busy === p.id} onClick={() => toggle(p)}>
                  <Led color={p.is_active ? "green" : "off"}>{p.is_active ? "On sale" : "Paused"}</Led>
                </Button>
              ) : (
                <span className="inline-block px-2 py-1.5"><Led color={p.is_active ? "green" : "off"}>{p.is_active ? "On sale" : "Paused"}</Led></span>
              )}
              {actions(p)}
            </div>
          </li>
        ))}
      </ul>
      <section data-tour="package-list" className="panel hidden overflow-x-auto sm:block">
        <table className="w-full min-w-[820px] text-left text-sm">
          <thead className="text-muted">
            <tr className="border-b border-line">
              <th scope="col" className="px-5 py-3 font-medium">Package</th>
              <th scope="col" className="px-5 py-3 font-medium">Price</th>
              <th scope="col" className="px-5 py-3 font-medium">Valid for</th>
              <th scope="col" className="px-5 py-3 font-medium">Speed (down / up)</th>
              {kind === "hotspot" ? (
                <>
                  <th scope="col" className="px-5 py-3 font-medium">Devices</th>
                  <th scope="col" className="px-5 py-3 font-medium">Data</th>
                </>
              ) : (
                <th scope="col" className="px-5 py-3 font-medium">IP pool</th>
              )}
              <th scope="col" className="px-5 py-3 font-medium">Routers</th>
              <th scope="col" className="px-5 py-3 font-medium">On sale</th>
              {canEdit && <th scope="col" className="px-5 py-3"><span className="sr-only">Actions</span></th>}
            </tr>
          </thead>
          <tbody className="divide-y divide-line">
            {items.map((p) => (
              <tr key={p.id} className={cx("transition-colors hover:bg-teal-soft/40", !p.is_active && "opacity-60")}>
                <td className="px-5 py-3.5">
                  <Link href={`/packages/${p.id}`} className="font-medium text-ink hover:text-teal">{p.name}</Link>
                  {p.description && <div className="max-w-xs truncate text-muted">{p.description}</div>}
                </td>
                <td className="px-5 py-3.5 font-mono tabular-nums text-ink">{money(p.price, p.currency)}</td>
                <td className="px-5 py-3.5 text-ink-2">{validity(p)}</td>
                <td className="px-5 py-3.5 text-ink-2">
                  <span className="text-ink">{speed(p.bandwidth.download_kbps)}</span> / {speed(p.bandwidth.upload_kbps)}
                  {p.bandwidth.name !== speed(p.bandwidth.download_kbps) && <div className="text-muted">{p.bandwidth.name}</div>}
                </td>
                {kind === "hotspot" ? (
                  <>
                    <td className="px-5 py-3.5 tabular-nums text-ink-2">{p.shared_users || "Any"}</td>
                    <td className="px-5 py-3.5 text-ink-2">{dataLimit(p.data_limit_mb)}</td>
                  </>
                ) : (
                  <td className="px-5 py-3.5 font-mono text-ink-2">{p.address_pool || <span className="font-sans text-muted">Router default</span>}</td>
                )}
                <td className="px-5 py-3.5 text-ink-2">{p.all_routers ? "All" : p.router_ids.length}</td>
                <td className="px-5 py-3.5">
                  {canEdit ? (
                    <Button variant="ghost" className="h-8 px-2" loading={busy === p.id} onClick={() => toggle(p)}
                      aria-label={p.is_active ? `Stop selling ${p.name}` : `Resume selling ${p.name}`}>
                      <Led color={p.is_active ? "green" : "off"}>{p.is_active ? "On sale" : "Paused"}</Led>
                    </Button>
                  ) : (
                    <Led color={p.is_active ? "green" : "off"}>{p.is_active ? "On sale" : "Paused"}</Led>
                  )}
                </td>
                {canEdit && <td className="px-5 py-3.5" data-tour="package-actions">{actions(p)}</td>}
              </tr>
            ))}
          </tbody>
        </table>
      </section>
      <p className="mt-3 text-sm text-muted">
        Pausing a package stops new sales. Customers who already bought it keep it until it expires. A package
        customers are still using can&apos;t be deleted: pause it, and delete it once they&apos;ve expired.
      </p>
    </>
  );
}
