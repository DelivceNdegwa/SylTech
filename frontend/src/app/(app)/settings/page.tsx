"use client";

import { useEffect, useState } from "react";

import { AddonPicker, NO_ADDONS } from "@/components/addon-picker";
import { YourDetails } from "@/components/your-details";
import { BusinessWifiName } from "@/components/wifi-name";
import { Alert, Button, SectionIntro, TextField } from "@/components/ui";
import { ADDONS, type Addon, api, ApiError, type CurrentISP, PAID_ADDONS } from "@/lib/api";
import { useSession } from "@/lib/session";

const EDITORS = ["owner", "admin"];

export default function SettingsPage() {
  const { isp, reload } = useSession();
  const [name, setName] = useState(isp?.name ?? "");
  const [email, setEmail] = useState(isp?.email ?? "");
  const [phone, setPhone] = useState(isp?.phone ?? "");
  const [addons, setAddons] = useState(isp?.addons ?? NO_ADDONS);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saved, setSaved] = useState(false);
  const [saving, setSaving] = useState(false);
  const [confirming, setConfirming] = useState<Addon[] | null>(null);

  useEffect(() => {
    if (!isp) return;
    setName(isp.name);
    setEmail(isp.email);
    setPhone(isp.phone);
    setAddons(isp.addons);
  }, [isp]);

  if (!isp) return <><YourDetails /><SectionIntro title="Business profile" body="Platform staff accounts have no business profile." /></>;

  const canEdit = EDITORS.includes(isp.role);
  const addonsDirty = ADDONS.some((a) => addons[a.key] !== isp.addons[a.key]);
  const dirty = addonsDirty || name.trim() !== isp.name || email.trim().toLowerCase() !== isp.email.toLowerCase() || phone.trim() !== isp.phone;

  async function onSubmit(e: React.FormEvent, accepted: Addon[] = []) {
    e.preventDefault();
    if (!isp) return;
    // Paid add-ons being switched on (or Team being switched off) need a clear yes first.
    const turningOn = PAID_ADDONS.filter((a) => addons[a] && !isp.addons[a]);
    const teamOff = isp.addons.team && !addons.team;
    if ((turningOn.some((a) => !accepted.includes(a)) || teamOff) && confirming === null) {
      setConfirming(turningOn);
      return;
    }
    setConfirming(null);
    setErrors({});
    setFormError("");
    setSaved(false);
    setSaving(true);
    const body: Record<string, unknown> = {};
    if (addonsDirty) body.addons = addons;
    if (accepted.length) body.accept_charges = accepted;
    if (name.trim() !== isp.name) body.name = name;
    if (email.trim().toLowerCase() !== isp.email.toLowerCase()) body.email = email.trim();
    if (phone.trim() !== isp.phone) body.phone = phone;
    try {
      await api<CurrentISP>("/isp/current", { method: "PATCH", body, ispId: isp.id });
      await reload();
      setSaved(true);
    } catch (err) {
      if (err instanceof ApiError) {
        const fields = err.fieldErrors();
        setErrors(fields);
        if (!Object.keys(fields).length) setFormError(err.message);
      } else setFormError("Couldn't reach Syltech. Check your connection and try again.");
    } finally {
      setSaving(false);
    }
  }

  return (
    <div data-tour="workspace" className="max-w-2xl">
      <YourDetails />
      <SectionIntro title="Business profile" body="Your business details. The name appears across your dashboard and, later, on customer receipts and the hotspot login page." />


      <form onSubmit={onSubmit} className="panel flex flex-col gap-6 px-6 py-6" noValidate>
        <div>
          <h2 className="label-mono">Business profile</h2>
          {!canEdit && <p className="mt-2 text-sm text-muted">Only the owner or an admin can change these details.</p>}
        </div>
        {formError && <Alert>{formError}</Alert>}
        {saved && !dirty && <Alert tone="teal">Saved. Your dashboard now shows the new details.</Alert>}

        <TextField label="Business name" required maxLength={120} disabled={!canEdit}
          value={name} onChange={(e) => { setName(e.target.value); setSaved(false); }} error={errors.name} />
        <div className="grid gap-5 sm:grid-cols-2">
          <TextField label="Contact email" type="email" autoComplete="email" disabled={!canEdit}
            value={email} onChange={(e) => { setEmail(e.target.value); setSaved(false); }} error={errors.email} />
          <TextField label="Contact phone" type="tel" autoComplete="tel" hint="e.g. 0712345678" disabled={!canEdit}
            value={phone} onChange={(e) => { setPhone(e.target.value); setSaved(false); }} error={errors.phone} />
        </div>

        <fieldset className="border-t border-line pt-5">
          <legend className="label-mono">Optional extras</legend>
          <p className="mb-3 mt-2 text-sm text-muted">Switch on what your business uses.</p>
          <AddonPicker value={addons} disabled={!canEdit} prices={isp.addon_prices} onChange={(v) => { setAddons(v); setSaved(false); }} />
        </fieldset>

        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-5">
          <p className="font-mono text-xs text-muted">Workspace ID · {isp.slug}</p>
          {canEdit && (
            <Button type="submit" loading={saving} disabled={!dirty || name.trim().length < 2}>
              Save changes
            </Button>
          )}
        </div>
      </form>
      <BusinessWifiName current={isp.wifi_name ?? ""} businessName={isp.name} canEdit={canEdit} onSaved={reload} />
      {confirming !== null && (
        <ConfirmCharges isp={isp} adding={confirming} teamOff={isp.addons.team && !addons.team} busy={saving}
          onCancel={() => setConfirming(null)}
          onConfirm={() => onSubmit({ preventDefault() {} } as React.FormEvent, confirming)} />
      )}
    </div>
  );
}

/** "This is billed": the rate for each paid add-on being switched on, and what switching Team off means. */
function ConfirmCharges({ isp, adding, teamOff, busy, onCancel, onConfirm }: {
  isp: CurrentISP; adding: Addon[]; teamOff: boolean; busy: boolean; onCancel: () => void; onConfirm: () => void;
}) {
  const name = (a: Addon) => ADDONS.find((x) => x.key === a)?.title ?? a;
  const staff = Math.max(0, isp.usage.staff.used - 1);
  return (
    <div className="fixed inset-0 z-50 grid place-items-end bg-black/50 sm:place-items-center sm:p-6" role="dialog" aria-modal="true" aria-labelledby="charges-h">
      <div className="panel w-full max-w-md rounded-b-none px-6 py-5 sm:rounded-b-[inherit]">
        <h2 id="charges-h" className="text-lg font-medium text-ink">{adding.length ? "This is billed" : "Switch off Team?"}</h2>
        {adding.length > 0 && (
          <>
            <p className="mt-1 text-sm text-ink-2">These extras are added to your monthly Syltech invoice:</p>
            <ul className="mt-3 flex flex-col gap-2">
              {adding.map((a) => {
                const p = isp.addon_prices[a];
                return (
                  <li key={a} className="rounded-md border border-line-strong px-3.5 py-2.5 text-sm">
                    <span className="font-medium text-ink">{name(a)}</span>
                    <span className="mt-0.5 block font-mono text-ink">{p ? `${p.currency} ${p.rate} ${p.unit}` : "Rate not set yet"}</span>
                    {p?.note && <span className="block text-xs text-muted">{p.note}</span>}
                    {a === "team" && p && <span className="mt-1 block text-xs text-ink-2">With {staff || "no"} staff today, that&rsquo;s {p.currency} {(Number(p.rate) * staff).toFixed(2)} a month. It changes as you add or remove people.</span>}
                  </li>
                );
              })}
            </ul>
          </>
        )}
        {teamOff && (
          <p className="mt-3 text-sm text-ink-2">Your staff will lose access{staff ? ` (${staff} ${staff === 1 ? "person" : "people"})` : ""} and stop being billed. You can switch it on and invite them again later.</p>
        )}
        <div className="mt-5 flex flex-wrap justify-end gap-2">
          <Button type="button" variant="ghost" onClick={onCancel}>Cancel</Button>
          <Button type="button" loading={busy} onClick={onConfirm}>{adding.length ? "I agree, switch on" : "Switch off"}</Button>
        </div>
      </div>
    </div>
  );
}
