"use client";

import { redirect } from "next/navigation";
import { useEffect, useState, type FormEvent } from "react";

import { Alert, Button, cx, PageHeader, Spinner, TextField } from "@/components/ui";
import { api, ApiError, type Tier } from "@/lib/api";
import { useSession } from "@/lib/session";

type Draft = {
  name: string;
  price_monthly: string;
  trial_days: string;
  max_routers: string;
  max_subscribers: string;
  max_staff: string;
  is_public: boolean;
  is_active: boolean;
};

const toDraft = (t: Tier): Draft => ({
  name: t.name,
  price_monthly: String(Number(t.price_monthly)),
  trial_days: t.trial_days?.toString() ?? "",
  max_routers: t.max_routers?.toString() ?? "",
  max_subscribers: t.max_subscribers?.toString() ?? "",
  max_staff: t.max_staff?.toString() ?? "",
  is_public: t.is_public,
  is_active: t.is_active,
});

const num = (v: string) => (v.trim() === "" ? null : Number(v));

export default function PlatformTiersPage() {
  const { user } = useSession();
  if (!user.is_platform_admin) redirect("/overview");
  return <PlatformTiersPageInner />;
}

function PlatformTiersPageInner() {
  const [tiers, setTiers] = useState<Tier[] | null>(null);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState("");

  async function load() {
    try {
      setTiers(await api<Tier[]>("/platform/tiers"));
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Couldn't load plans.");
    }
  }
  useEffect(() => {
    load();
  }, []);

  function onSaved(t: Tier, message: string) {
    setTiers((list) => list && list.map((x) => (x.id === t.id ? t : t.is_default_signup ? { ...x, is_default_signup: false } : x)));
    setSaved(message);
    setTimeout(() => setSaved(""), 3000);
  }

  return (
    <>
      <PageHeader
        title="Plans"
        description="What each ISP plan allows. Changes apply to every ISP on the plan straight away. Leave a limit empty for unlimited. Subscribers are never capped: they're priced by the Tariff."
      />
      <div className="mb-4 min-h-[1px]" aria-live="polite">
        {saved && <Alert tone="teal">{saved}</Alert>}
        {error && <Alert>{error}</Alert>}
      </div>
      {!tiers ? (
        <Spinner label="Loading plans" />
      ) : (
        <div className="flex flex-col gap-4">
          {tiers.map((t) => (
            <TierRow key={t.id} tier={t} onSaved={onSaved} onError={setError} />
          ))}
          <NewTier onCreated={(t) => setTiers((l) => [...(l ?? []), t])} onError={setError} />
        </div>
      )}
    </>
  );
}

function TierRow({ tier, onSaved, onError }: { tier: Tier; onSaved: (t: Tier, m: string) => void; onError: (m: string) => void }) {
  const [d, setD] = useState<Draft>(toDraft(tier));
  const [saving, setSaving] = useState(false);
  useEffect(() => setD(toDraft(tier)), [tier]);
  const dirty = JSON.stringify(d) !== JSON.stringify(toDraft(tier));
  const set = (k: keyof Draft) => (e: React.ChangeEvent<HTMLInputElement>) =>
    setD((x) => ({ ...x, [k]: e.target.type === "checkbox" ? e.target.checked : e.target.value }));

  async function save(body: Record<string, unknown>, message: string) {
    setSaving(true);
    try {
      onSaved(await api<Tier>(`/platform/tiers/${tier.id}`, { method: "PATCH", body }), message);
    } catch (err) {
      onError(err instanceof ApiError ? err.message : "Couldn't save the plan.");
    } finally {
      setSaving(false);
    }
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    save(
      {
        name: d.name,
        price_monthly: d.price_monthly || "0",
        trial_days: num(d.trial_days),
        max_routers: num(d.max_routers),
        max_subscribers: null, // never capped: billed by the tariff
        max_staff: num(d.max_staff),
        is_public: d.is_public,
        is_active: d.is_active,
      },
      `${d.name} plan saved.`,
    );
  }

  return (
    <form onSubmit={onSubmit} className={cx("rounded-xl border bg-surface px-6 py-5", tier.is_default_signup ? "border-teal/50" : "border-line")}>
      <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <h2 className="text-lg font-semibold text-ink">{tier.name}</h2>
          {tier.is_default_signup && (
            <span className="rounded-full bg-teal-soft px-2.5 py-0.5 text-xs font-medium text-teal">New ISPs start here</span>
          )}
          {!tier.is_active && <span className="rounded-full bg-surface-2 px-2.5 py-0.5 text-xs text-muted">Inactive</span>}
        </div>
        {!tier.is_default_signup && tier.is_active && (
          <Button type="button" variant="ghost" className="h-8 px-3 text-sm" disabled={saving}
            onClick={() => save({ is_default_signup: true }, `New ISPs now start on ${tier.name}.`)}>
            Make the sign-up plan
          </Button>
        )}
      </div>
      <div className="grid gap-4 sm:grid-cols-3 lg:grid-cols-6">
        <TextField label="Name" value={d.name} onChange={set("name")} className="lg:col-span-2" />
        <TextField label={`Price / month (${tier.currency})`} type="number" min={0} value={d.price_monthly} onChange={set("price_monthly")} />
        <TextField label="Routers" type="number" min={0} placeholder="Unlimited" value={d.max_routers} onChange={set("max_routers")} />
        <TextField label="Team members" type="number" min={1} placeholder="Unlimited" value={d.max_staff} onChange={set("max_staff")} />
        <TextField label="Trial length (days)" type="number" min={1} placeholder="No expiry" value={d.trial_days} onChange={set("trial_days")} className="lg:col-span-2" />
        <label className="flex items-center gap-2 self-end pb-2.5 text-sm text-ink">
          <input type="checkbox" checked={d.is_public} onChange={set("is_public")} className="size-4 accent-[var(--teal)]" />
          Show on sign-up page
        </label>
        <label className="flex items-center gap-2 self-end pb-2.5 text-sm text-ink">
          <input type="checkbox" checked={d.is_active} onChange={set("is_active")} className="size-4 accent-[var(--teal)]" />
          Active
        </label>
        <div className="flex items-end justify-end gap-2 lg:col-span-2">
          {dirty && (
            <Button type="button" variant="ghost" onClick={() => setD(toDraft(tier))}>
              Discard
            </Button>
          )}
          <Button type="submit" disabled={!dirty} loading={saving}>
            Save plan
          </Button>
        </div>
      </div>
    </form>
  );
}

function NewTier({ onCreated, onError }: { onCreated: (t: Tier) => void; onError: (m: string) => void }) {
  const [open, setOpen] = useState(false);
  const [name, setName] = useState("");
  const [saving, setSaving] = useState(false);
  if (!open)
    return (
      <div>
        <Button variant="secondary" onClick={() => setOpen(true)}>Add a plan</Button>
      </div>
    );
  async function create(e: FormEvent) {
    e.preventDefault();
    setSaving(true);
    try {
      const code = name.toLowerCase().trim().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
      onCreated(await api<Tier>("/platform/tiers", { method: "POST", body: { name, code, sort_order: 10 } }));
      setOpen(false);
      setName("");
    } catch (err) {
      onError(err instanceof ApiError ? err.message : "Couldn't create the plan.");
    } finally {
      setSaving(false);
    }
  }
  return (
    <form onSubmit={create} className="flex flex-wrap items-end gap-3 rounded-xl border border-dashed border-line-strong bg-surface/60 px-6 py-5">
      <TextField label="New plan name" placeholder="e.g. Growth" value={name} onChange={(e) => setName(e.target.value)} className="min-w-64" autoFocus />
      <Button type="submit" loading={saving} disabled={name.trim().length < 2}>Create plan</Button>
      <Button type="button" variant="ghost" onClick={() => setOpen(false)}>Cancel</Button>
    </form>
  );
}
