"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState, type FormEvent } from "react";
import { ArrowLeft } from "lucide-react";

import { DetourLink } from "@/components/detour-banner";
import { SpeedForm } from "@/components/speeds-panel";
import { Alert, Button, cx, PageHeader, Segmented, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { detourParams, returnTo, takeReturn } from "@/lib/detour";
import { type Bandwidth, type Kind, KIND_LABEL, type Package, speed, type Unit, UNITS } from "@/lib/packages";
import { forget, MODE_LABEL, type RouterPage, usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";

const QUICK: Record<Kind, { value: string; unit: Unit; label: string }[]> = {
  hotspot: [
    { value: "1", unit: "hours", label: "1 hour" },
    { value: "3", unit: "hours", label: "3 hours" },
    { value: "1", unit: "days", label: "1 day" },
    { value: "7", unit: "days", label: "1 week" },
    { value: "1", unit: "months", label: "1 month" },
  ],
  pppoe: [
    { value: "7", unit: "days", label: "1 week" },
    { value: "1", unit: "months", label: "1 month" },
    { value: "3", unit: "months", label: "3 months" },
  ],
};

export function PackageForm({ initial, kind: initialKind }: { initial?: Package; kind: Kind }) {
  const nav = useRouter();
  const { isp } = useSession();
  const canEdit = ["owner", "admin"].includes(isp?.role ?? "");
  const { data: speeds, refresh: refreshSpeeds } = usePoll(() => api<Bandwidth[]>("/bandwidths"), 120000, [], "bandwidths");
  const { data: routers } = usePoll(() => api<RouterPage>("/routers?page_size=100"), 120000, [], "routers");

  const [kind, setKind] = useState<Kind>(initial?.kind ?? initialKind);
  const [name, setName] = useState(initial?.name ?? "");
  const [description, setDescription] = useState(initial?.description ?? "");
  const [bandwidthId, setBandwidthId] = useState(initial?.bandwidth.id ?? "");
  const [price, setPrice] = useState(initial ? String(Number(initial.price)) : "");
  const [vValue, setVValue] = useState(initial ? String(initial.validity_value) : kind === "pppoe" ? "1" : "1");
  const [vUnit, setVUnit] = useState<Unit>(initial?.validity_unit ?? (kind === "pppoe" ? "months" : "hours"));
  const [devices, setDevices] = useState(initial ? (initial.shared_users ? String(initial.shared_users) : "") : "1");
  const [dataCap, setDataCap] = useState(initial?.data_limit_mb ? String(initial.data_limit_mb / 1024) : "");
  const [pool, setPool] = useState(initial?.address_pool ?? "");
  const [allRouters, setAllRouters] = useState(initial?.all_routers ?? true);
  const [routerIds, setRouterIds] = useState<string[]>(initial?.router_ids ?? []);
  const [active, setActive] = useState(initial?.is_active ?? true);
  const [broadcasts, setBroadcasts] = useState(initial?.allow_broadcasts ?? true);
  const [addingSpeed, setAddingSpeed] = useState(false);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [confirmDelete, setConfirmDelete] = useState(false);

  // Came back from adding a router for this package: restore what was typed and pick the new router.
  useEffect(() => {
    if (initial) return;
    const back = takeReturn<Draft>();
    const d = back.draft;
    if (d) {
      setKind(d.kind); setName(d.name); setDescription(d.description); setBandwidthId(d.bandwidthId); setPrice(d.price);
      setVValue(d.vValue); setVUnit(d.vUnit); setDevices(d.devices); setDataCap(d.dataCap); setPool(d.pool);
      setAllRouters(d.allRouters); setRouterIds(d.routerIds); setActive(d.active); setBroadcasts(d.broadcasts);
    }
    const made = back.made("router");
    if (made) { setAllRouters(false); setRouterIds((ids) => (ids.includes(made) ? ids : [...ids, made])); }
  }, [initial]);

  const draft = (): Draft => ({ kind, name, description, bandwidthId, price, vValue, vUnit, devices, dataCap, pool, allRouters, routerIds, active, broadcasts });
  const eligible = (routers?.items ?? []).filter((r) => r.mode === "both" || r.mode === kind);
  const chosenSpeed = speeds?.find((s) => s.id === bandwidthId);

  function done(id?: string) {
    forget("packages");
    forget("package-sync");
    const { then } = detourParams();
    nav.push((then && id ? returnTo(then, `package:${id}`) : "/packages") as never);
  }

  async function submit(e: FormEvent) {
    e.preventDefault();
    setErrors({});
    setFormError("");
    setSaving(true);
    const body = {
      kind,
      name: name.trim(),
      description: description.trim(),
      bandwidth_id: bandwidthId,
      price: price || "0",
      validity_value: Number(vValue),
      validity_unit: vUnit,
      shared_users: devices === "" ? 0 : Number(devices), // empty = any number of devices
      data_limit_mb: kind === "hotspot" && dataCap ? Math.round(Number(dataCap) * 1024) : null,
      address_pool: kind === "pppoe" ? pool.trim() : "",
      is_active: active,
      allow_broadcasts: broadcasts,
      all_routers: allRouters,
      router_ids: allRouters ? [] : routerIds,
    };
    try {
      const saved = await api<Package>(initial ? `/packages/${initial.id}` : "/packages", { method: initial ? "PUT" : "POST", body });
      done(saved.id);
    } catch (err) {
      if (err instanceof ApiError) {
        const f = err.fieldErrors();
        setErrors(f);
        if (!Object.keys(f).length || f.non_field) setFormError(f.non_field ?? err.message);
      } else setFormError("Couldn't reach Syltech. Check your connection and try again.");
      setSaving(false);
    }
  }

  async function remove() {
    if (!initial) return;
    setDeleting(true);
    try {
      await api(`/packages/${initial.id}`, { method: "DELETE" });
      done();
    } catch (err) {
      setFormError(err instanceof ApiError ? err.message : "Couldn't reach Syltech.");
      setDeleting(false);
    }
  }

  if (!speeds) return <Spinner label="Loading" />;

  return (
    <div className="max-w-3xl">
      <Link href="/packages" className="mb-6 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink">
        <ArrowLeft size={15} /> Packages
      </Link>
      <PageHeader
        title={initial ? initial.name : `New ${KIND_LABEL[kind]} package`}
        description={kind === "hotspot"
          ? "Wi-Fi customers buy this on your hotspot page. It ends when the time runs out."
          : "A home or business plan. The customer's PPPoE login stops working when it expires."}
      />

      <form onSubmit={submit} className="panel flex flex-col gap-6 px-6 py-6" noValidate>
        {formError && <Alert>{formError}</Alert>}
        {!canEdit && <Alert tone="amber">Only the owner or an admin can change packages.</Alert>}

        {!initial && (
          <Segmented label="Package type" value={kind} disabled={!canEdit}
            options={[{ value: "hotspot", label: "Hotspot" }, { value: "pppoe", label: "PPPoE" }]}
            onChange={(k) => { setKind(k); setVValue("1"); setVUnit(k === "pppoe" ? "months" : "hours"); }} />
        )}

        <div className="grid gap-5 sm:grid-cols-2">
          <TextField label="Package name" required maxLength={60} disabled={!canEdit} value={name}
            onChange={(e) => setName(e.target.value)} error={errors.name}
            placeholder={kind === "hotspot" ? "e.g. 1 Hour" : "e.g. Home 5 Mbps"}
            hint="Shown to customers and as the profile name in WinBox." />
          <TextField label="Price (KES)" inputMode="decimal" required disabled={!canEdit} value={price}
            onChange={(e) => setPrice(e.target.value)} error={errors.price} placeholder={kind === "hotspot" ? "20" : "1500"} />
        </div>

        <fieldset className="flex flex-col gap-3">
          <legend className="mb-1.5 text-sm font-medium text-ink">Valid for</legend>
          <div className="flex flex-wrap gap-2">
            {QUICK[kind].map((q) => {
              const on = vValue === q.value && vUnit === q.unit;
              return (
                <button key={q.label} type="button" disabled={!canEdit} onClick={() => { setVValue(q.value); setVUnit(q.unit); }}
                  aria-pressed={on}
                  className={cx("h-8 rounded-md border px-3 text-sm transition-colors",
                    on ? "border-ink bg-ink font-medium text-page" : "border-line-strong text-ink-2 hover:text-ink")}>
                  {q.label}
                </button>
              );
            })}
          </div>
          <div className="grid max-w-sm grid-cols-2 gap-3">
            <TextField label="Amount" inputMode="numeric" disabled={!canEdit} value={vValue}
              onChange={(e) => setVValue(e.target.value.replace(/\D/g, ""))} error={errors.validity_value} />
            <SelectField label="Unit" disabled={!canEdit} value={vUnit} onChange={(e) => setVUnit(e.target.value as Unit)}>
              {UNITS.map((u) => <option key={u.value} value={u.value}>{u.many[0].toUpperCase() + u.many.slice(1)}</option>)}
            </SelectField>
          </div>
          <p className="text-sm text-muted">The clock starts when the customer pays.</p>
        </fieldset>

        <div className="flex flex-col gap-2">
          {speeds.length === 0 || addingSpeed ? (
            <>
              <p className="text-sm font-medium text-ink">Speed</p>
              {speeds.length === 0 && <p className="text-sm text-muted">You have no speeds yet. Add the first one here.</p>}
              <SpeedForm embedded initial={null} onCancel={() => setAddingSpeed(false)}
                onDone={(b) => { setAddingSpeed(false); setBandwidthId(b.id); refreshSpeeds(); }} />
            </>
          ) : (
            <div className="flex flex-wrap items-end gap-3">
              <SelectField label="Speed" className="min-w-64 flex-1" disabled={!canEdit} value={bandwidthId}
                onChange={(e) => setBandwidthId(e.target.value)} error={errors.bandwidth_id}
                hint={chosenSpeed ? `${speed(chosenSpeed.download_kbps)} down, ${speed(chosenSpeed.upload_kbps)} up` : undefined}>
                <option value="" disabled>Choose a speed</option>
                {speeds.map((s) => <option key={s.id} value={s.id}>{s.name} ({speed(s.download_kbps)} / {speed(s.upload_kbps)})</option>)}
              </SelectField>
              {canEdit && <Button type="button" variant="secondary" className={chosenSpeed ? "mb-7" : undefined} onClick={() => setAddingSpeed(true)}>New speed</Button>}
            </div>
          )}
        </div>

        {kind === "hotspot" ? (
          <div className="grid gap-5 sm:grid-cols-2">
            <TextField label="Devices at once" inputMode="numeric" disabled={!canEdit} value={devices}
              onChange={(e) => setDevices(e.target.value.replace(/\D/g, ""))} error={errors.shared_users}
              placeholder="Any number"
              hint="How many phones or laptops can be online on one purchase at the same time. Leave empty for any number." />
            <TextField label="Data limit (GB)" inputMode="decimal" disabled={!canEdit} value={dataCap}
              onChange={(e) => setDataCap(e.target.value)} error={errors.data_limit_mb}
              placeholder="Unlimited" hint="Leave empty for unlimited data." />
          </div>
        ) : (
          <TextField label="IP pool on the router" disabled={!canEdit} value={pool} className="max-w-sm"
            onChange={(e) => setPool(e.target.value)} error={errors.address_pool} placeholder="Router default"
            hint="Optional. The name of an IP pool on your router (IP → Pool) that customers get addresses from." />
        )}

        <TextField label="Description" disabled={!canEdit} maxLength={160} value={description}
          onChange={(e) => setDescription(e.target.value)} error={errors.description} placeholder="Optional, shown to customers" />

        <fieldset className="flex flex-col gap-3 border-t border-line pt-5">
          <legend className="label-mono">Routers</legend>
          <label className="mt-2 flex items-center gap-2.5 text-sm text-ink">
            <input type="radio" name="scope" checked={allRouters} disabled={!canEdit} onChange={() => setAllRouters(true)} className="accent-white" />
            All my {kind === "hotspot" ? "hotspot" : "PPPoE"} routers, including ones I add later
          </label>
          <label className="flex items-center gap-2.5 text-sm text-ink">
            <input type="radio" name="scope" checked={!allRouters} disabled={!canEdit} onChange={() => setAllRouters(false)} className="accent-white" />
            Only these routers
          </label>
          {!allRouters && (
            <div className="ml-6 flex flex-col gap-2">
              {eligible.length === 0 && <p className="text-sm text-muted">None of your routers serve {KIND_LABEL[kind]} customers.</p>}
              {canEdit && !initial && (
                <DetourLink to="/routers/new" label={`the ${KIND_LABEL[kind]} package`} draft={draft}>+ Add a router, then come back</DetourLink>
              )}
              {eligible.map((r) => (
                <label key={r.id} className="flex items-center gap-2.5 text-sm text-ink-2">
                  <input type="checkbox" className="size-4 accent-[var(--teal)]" disabled={!canEdit} checked={routerIds.includes(r.id)}
                    onChange={(e) => setRouterIds((ids) => (e.target.checked ? [...ids, r.id] : ids.filter((x) => x !== r.id)))} />
                  <span className="text-ink">{r.name}</span> <span className="text-muted">{[r.site, MODE_LABEL[r.mode]].filter(Boolean).join(", ")}</span>
                </label>
              ))}
              {errors.router_ids && <p className="text-sm text-led-red">{errors.router_ids}</p>}
            </div>
          )}
        </fieldset>

        <label className="flex items-center gap-2.5 border-t border-line pt-5 text-sm text-ink">
          <input type="checkbox" className="size-4 accent-[var(--teal)]" checked={active} disabled={!canEdit} onChange={(e) => setActive(e.target.checked)} />
          On sale (customers can buy it)
        </label>
        <label className="-mt-2 flex items-center gap-2.5 text-sm text-ink">
          <input type="checkbox" className="size-4 accent-[var(--teal)]" checked={broadcasts} disabled={!canEdit} onChange={(e) => setBroadcasts(e.target.checked)} />
          Customers on it can get broadcasts (offers, notices)
        </label>

        {canEdit && (
          <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-5">
            <Button type="submit" loading={saving} disabled={!name.trim() || !bandwidthId || !price || !vValue}>
              {initial ? "Save package" : "Create package"}
            </Button>
            {initial && (confirmDelete ? (
              <span className="flex items-center gap-2 text-sm text-ink-2">
                Delete for good? It is removed from your routers.
                <Button type="button" variant="danger" loading={deleting} onClick={remove}>Delete</Button>
                <Button type="button" variant="ghost" onClick={() => setConfirmDelete(false)}>Keep</Button>
              </span>
            ) : (
              <Button type="button" variant="ghost" onClick={() => setConfirmDelete(true)}>Delete package</Button>
            ))}
          </div>
        )}
      </form>
    </div>
  );
}

type Draft = {
  kind: Kind; name: string; description: string; bandwidthId: string; price: string; vValue: string; vUnit: Unit;
  devices: string; dataCap: string; pool: string; allRouters: boolean; routerIds: string[]; active: boolean; broadcasts: boolean;
};
