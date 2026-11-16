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

const suggest = (name: string) =>
  name.toLowerCase().normalize("NFKD").replace(/[^a-z0-9 ]/g, "").trim().split(/\s+/).filter(Boolean).slice(0, 2).join(".").slice(0, 32);

export default function NewSubscriberPage() {
  const nav = useRouter();
  const { data: routers } = usePoll(() => api<RouterPage>("/routers?page_size=100"), 120000, [], "routers");
  const { data: packages } = usePoll(() => api<PackageList>("/packages"), 120000, [], "packages");
  const [kind, setKind] = useState<"pppoe" | "hotspot">("pppoe");
  const [name, setName] = useState("");
  const [phone, setPhone] = useState("");
  const [location, setLocation] = useState("");
  const [routerId, setRouterId] = useState("");
  const [username, setUsername] = useState("");
  const [usernameTouched, setUsernameTouched] = useState(false);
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
      setName((n) => n || o.account?.name || o.full_name);
      setPhone((p) => p || (o.phone ? `0${o.phone.slice(3)}` : ""));
      setLocation((l) => l || o.location);
    }).catch(() => {});
  }, []);

  // Back from adding a router or package for this customer: restore the form and pick the new one.
  useEffect(() => {
    const back = takeReturn<Draft>();
    const d = back.draft;
    if (d) {
      setKind(d.kind); setName(d.name); setPhone(d.phone); setLocation(d.location); setRouterId(d.routerId);
      setUsername(d.username); setUsernameTouched(d.usernameTouched); setMac(d.mac); setPackageId(d.packageId);
    }
    const r = back.made("router");
    const p = back.made("package");
    if (r) setRouterId(r);
    if (p) setPackageId(p);
  }, []);
  const draft = (): Draft => ({ kind, name, phone, location, routerId, username, usernameTouched, mac, packageId });

  const eligibleRouters = (routers?.items ?? []).filter((r) => r.mode === "both" || r.mode === kind);
  const eligiblePackages = useMemo(() => (packages?.items ?? []).filter((p) => p.kind === kind && p.is_active), [packages, kind]);
  const chosen = eligiblePackages.find((p) => p.id === packageId);
  const shownUsername = usernameTouched ? username : suggest(name);

  async function submit(e: FormEvent) {
    e.preventDefault();
    setErrors({});
    setFormError("");
    setSaving(true);
    const body: Record<string, unknown> = { kind, full_name: name, phone, location, router_id: routerId || null, package_id: packageId || null,
      same_customer_as: forSub?.id ?? null };
    if (kind === "pppoe") Object.assign(body, { username: shownUsername, password, mac_address: mac });
    else body.mac_address = mac;
    try {
      const sub = await api<SubscriberDetail>("/subscribers", { method: "POST", body });
      forget("subs:");
      nav.replace(`/subscribers/${sub.id}${kind === "pppoe" ? "?new=1" : ""}`);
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

        <div className="grid gap-5 sm:grid-cols-2">
          <TextField label={kind === "pppoe" ? "Full name" : "Name (optional)"} value={name} onChange={(e) => setName(e.target.value)} error={errors.full_name} autoFocus />
          <TextField label="Phone" type="tel" placeholder="0712 345 678" value={phone} onChange={(e) => setPhone(e.target.value)} error={errors.phone}
            hint="Used for M-Pesa prompts and reminders." />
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
            <div className="grid gap-5 sm:grid-cols-3">
              <TextField label="PPPoE username" spellCheck={false} autoCapitalize="none" value={shownUsername}
                onChange={(e) => { setUsername(e.target.value); setUsernameTouched(true); }} error={errors.username} hint="Suggested from the name." />
              <TextField label="Password" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)}
                error={errors.password} hint="Leave empty to generate one." />
              <TextField label="Lock to device (MAC)" placeholder="Optional" spellCheck={false} value={mac} onChange={(e) => setMac(e.target.value)}
                error={errors.mac_address} hint="Only this router/CPE can log in." />
            </div>
          </>
        ) : (
          <div className="grid gap-5 sm:grid-cols-2">
            <TextField label="Device MAC address" placeholder="AA:BB:CC:DD:EE:FF" spellCheck={false} value={mac} onChange={(e) => setMac(e.target.value)}
              error={errors.mac_address} hint="Shown in the phone's Wi-Fi settings, or in WinBox → IP → Hotspot → Hosts." />
            <SelectField label="Router" value={routerId} onChange={(e) => setRouterId(e.target.value)} error={errors.router_id}>
              <option value="">All my hotspot routers</option>
              {eligibleRouters.map((r) => <option key={r.id} value={r.id}>{r.name}</option>)}
            </SelectField>
          </div>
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
          <Button type="submit" loading={saving} disabled={kind === "pppoe" ? !routerId || !shownUsername : !mac}>Add subscriber</Button>
        </div>
      </form>
    </div>
  );
}

type Draft = {
  kind: "pppoe" | "hotspot"; name: string; phone: string; location: string; routerId: string;
  username: string; usernameTouched: boolean; mac: string; packageId: string;
};
