"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useMemo, useState, type FormEvent } from "react";
import { ArrowLeft } from "lucide-react";

import { DetourLink } from "@/components/detour-banner";
import { Alert, Button, PageHeader, Segmented, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { takeReturn } from "@/lib/detour";
import { type PackageList, validity } from "@/lib/packages";
import { forget, type RouterPage, usePoll } from "@/lib/routers";
import type { SubscriberDetail } from "@/lib/subscribers";

/** What the name field may hold: their username on the router (no spaces). */
const asUsername = (v: string) => v.normalize("NFKD").replace(/\s+/g, ".").replace(/[^A-Za-z0-9._@-]/g, "").slice(0, 64);

export default function NewSubscriberPage() {
  const nav = useRouter();
  const { data: routers } = usePoll(() => api<RouterPage>("/routers?page_size=100"), 120000, [], "routers");
  const { data: packages } = usePoll(() => api<PackageList>("/packages"), 120000, [], "packages");
  const [kind, setKind] = useState<"pppoe" | "hotspot">("pppoe");
  const [name, setName] = useState("");  // their username on the router (required)
  const [fullName, setFullName] = useState("");
  const [phone, setPhone] = useState("");
  const [location, setLocation] = useState("");
  const [routerId, setRouterId] = useState("");
  const [password, setPassword] = useState("");
  const [mac, setMac] = useState("");
  const [packageId, setPackageId] = useState("");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);

  // "Add another service for Jane": start from her details and link the new service to her.
  const [forSub, setForSub] = useState<SubscriberDetail | null>(null);
  useEffect(() => {
    const id = new URLSearchParams(window.location.search).get("for");
    if (!id) return;
    api<SubscriberDetail>(`/subscribers/${id}`).then((o) => {
      setForSub(o);
      setFullName((n) => n || o.account?.name || o.full_name);
      setPhone((p) => p || (o.phone ? `0${o.phone.slice(3)}` : ""));
      setLocation((l) => l || o.location);
    }).catch(() => {});
  }, []);

  // Back from adding a router or package for this customer: restore the form and pick the new one.
  useEffect(() => {
    const back = takeReturn<Draft>();
    const d = back.draft;
    if (d) {
      setKind(d.kind); setName(d.name); setFullName(d.fullName ?? ""); setPhone(d.phone); setLocation(d.location); setRouterId(d.routerId);
      setMac(d.mac); setPackageId(d.packageId);
    }
    const r = back.made("router");
    const p = back.made("package");
    if (r) setRouterId(r);
    if (p) setPackageId(p);
  }, []);
  const draft = (): Draft => ({ kind, name, fullName, phone, location, routerId, mac, packageId });

  const eligibleRouters = (routers?.items ?? []).filter((r) => r.mode === "both" || r.mode === kind);
  const eligiblePackages = useMemo(() => (packages?.items ?? []).filter((p) => p.kind === kind && p.is_active), [packages, kind]);
  const chosen = eligiblePackages.find((p) => p.id === packageId);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setErrors({});
    setFormError("");
    setSaving(true);
    const body: Record<string, unknown> = { kind, username: name, full_name: fullName, phone, location, router_id: routerId || null,
      package_id: packageId || null, same_customer_as: forSub?.id ?? null };
    if (kind === "pppoe") Object.assign(body, { password, mac_address: mac });
    try {
      const sub = await api<SubscriberDetail>("/subscribers", { method: "POST", body });
      forget("subs:");
      nav.replace(`/subscribers/${sub.id}?new=1`);
    } catch (err) {
      if (err instanceof ApiError) {
        const f = err.fieldErrors();
        setErrors(f);
        setFormError(f.non_field ?? (Object.keys(f).length ? "" : err.message));
      } else setFormError("Couldn't reach Syltech. Check your connection and try again.");
      setSaving(false);
    }
  }

  if (!routers || !packages) return <Spinner label="Loading" />;

  return (
    <div className="max-w-3xl">
      <Link href="/subscribers" className="mb-6 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink"><ArrowLeft size={15} /> Subscribers</Link>
      <PageHeader title={forSub ? `Another service for ${(forSub.account?.name || forSub.full_name || "this customer").split(" ")[0]}` : "Add a subscriber"}
        description={forSub
          ? "A second line or a hotspot device for the same customer. It gets its own login, package and expiry, and shows under their services."
          : "Syltech creates their login on your router. Give them a package now (e.g. paid in cash) or later."} />
      <form onSubmit={submit} className="panel flex flex-col gap-6 px-6 py-6" noValidate>
        {formError && <Alert>{formError}</Alert>}
        <Segmented label="Type" value={kind} onChange={(k) => { setKind(k); setPackageId(""); setRouterId(""); }}
          options={[{ value: "pppoe", label: "PPPoE (home / business)" }, { value: "hotspot", label: "Hotspot device" }]} />

        <div className="grid gap-5 sm:grid-cols-2" data-tour="sub-name">
          <TextField label="Name" placeholder="e.g. jane.w" spellCheck={false} autoCapitalize="none" autoComplete="off" value={name}
            onChange={(e) => setName(asUsername(e.target.value))} error={errors.username} autoFocus
            hint={`Their username on the router${kind === "hotspot" ? ", and also their password" : ""}. No spaces. Already taken? We add a number: john1, john2.`} />
          <TextField label="Full name (optional)" placeholder="Jane Wanjiku" value={fullName} onChange={(e) => setFullName(e.target.value)} error={errors.full_name} />
          <TextField label="Phone" type="tel" placeholder="0712 345 678" value={phone} onChange={(e) => setPhone(e.target.value)} error={errors.phone}
            hint="Used for M-Pesa prompts and reminders." />
          {kind === "hotspot" && (
            <SelectField label="Router" value={routerId} onChange={(e) => setRouterId(e.target.value)} error={errors.router_id}>
              <option value="">All my hotspot routers</option>
              {eligibleRouters.map((r) => <option key={r.id} value={r.id}>{r.name}</option>)}
            </SelectField>
          )}
        </div>

        {kind === "pppoe" && eligibleRouters.length === 0 && (
          <Alert tone="amber">
            PPPoE customers log in through a router, and none of yours serve PPPoE yet.{" "}
            <DetourLink to="/routers/new" label="the new subscriber" draft={draft}>Add a router, then come back</DetourLink>
          </Alert>
        )}
        {kind === "pppoe" ? (
          <>
            <div className="grid gap-5 sm:grid-cols-2">
              <SelectField label="Router" value={routerId} onChange={(e) => setRouterId(e.target.value)} error={errors.router_id}>
                <option value="" disabled>Choose the router they connect through</option>
                {eligibleRouters.map((r) => <option key={r.id} value={r.id}>{r.name}{r.site ? ` · ${r.site}` : ""}</option>)}
              </SelectField>
              <TextField label="Location" placeholder="Estate, building, house no." value={location} onChange={(e) => setLocation(e.target.value)} error={errors.location} />
            </div>
            <div className="grid gap-5 sm:grid-cols-2">
              <TextField label="Password" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)}
                error={errors.password} hint="Leave empty to generate one." />
              <TextField label="Lock to device (MAC)" placeholder="Optional" spellCheck={false} value={mac} onChange={(e) => setMac(e.target.value)}
                error={errors.mac_address} hint="Only this router/CPE can log in." />
            </div>
          </>
        ) : (
          <p className="rounded-lg bg-page px-4 py-3 text-sm text-ink-2" data-tour="sub-device">
            <span className="font-medium text-ink">No MAC address needed.</span> The first time they sign in on your Wi-Fi with this name,
            Syltech links that phone to them. In their customer account they see how to connect until then.
          </p>
        )}

        <fieldset className="flex flex-col gap-3 border-t border-line pt-5">
          <legend className="label-mono">Package</legend>
          <SelectField label="Start a package now" value={packageId} onChange={(e) => setPackageId(e.target.value)} error={errors.package_id}
            hint={chosen ? `${money(chosen.price)} for ${validity(chosen)}, starting now. Recorded as added by staff.` : "Optional. They can also pay by M-Pesa later."}>
            <option value="">No package yet</option>
            {eligiblePackages.map((p) => <option key={p.id} value={p.id}>{p.name} · {money(p.price)} · {validity(p)}</option>)}
          </SelectField>
          <p className="flex flex-wrap gap-x-1.5 text-sm text-muted">
            {eligiblePackages.length === 0 && <span>No {kind === "pppoe" ? "PPPoE" : "hotspot"} packages on sale yet.</span>}
            <DetourLink to={`/packages/new?kind=${kind}`} label="the new subscriber" draft={draft}>
              {eligiblePackages.length === 0 ? "Create one, then come back" : "+ New package"}
            </DetourLink>
          </p>
        </fieldset>

        <div className="flex items-center justify-end gap-3 border-t border-line pt-5">
          <Button type="submit" loading={saving} disabled={name.length < 3 || (kind === "pppoe" && !routerId)}>Add subscriber</Button>
        </div>
      </form>
    </div>
  );
}

type Draft = {
  kind: "pppoe" | "hotspot"; name: string; fullName?: string; phone: string; location: string; routerId: string;
  mac: string; packageId: string;
};
