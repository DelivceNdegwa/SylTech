"use client";

import Link from "next/link";
import { useEffect, useState } from "react";
import { ChevronRight, Wallet } from "lucide-react";

import { AddonPicker, NO_ADDONS } from "@/components/addon-picker";
import { Alert, Button, PageHeader, TextField } from "@/components/ui";
import { ADDONS, api, ApiError, type CurrentISP } from "@/lib/api";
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

  useEffect(() => {
    if (!isp) return;
    setName(isp.name);
    setEmail(isp.email);
    setPhone(isp.phone);
    setAddons(isp.addons);
  }, [isp]);

  if (!isp) return <PageHeader title="Settings" description="Platform staff accounts have no business profile." />;

  const canEdit = EDITORS.includes(isp.role);
  const addonsDirty = ADDONS.some((a) => addons[a.key] !== isp.addons[a.key]);
  const dirty = addonsDirty || name.trim() !== isp.name || email.trim().toLowerCase() !== isp.email.toLowerCase() || phone.trim() !== isp.phone;

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!isp) return;
    setErrors({});
    setFormError("");
    setSaved(false);
    setSaving(true);
    const body: Record<string, unknown> = {};
    if (addonsDirty) body.addons = addons;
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
    <div className="max-w-2xl">
      <PageHeader title="Settings" description="Your business details. The name appears across your dashboard and, later, on customer receipts and the hotspot login page." />

      <Link href="/settings/payments" className="panel group mb-4 flex items-center gap-4 px-6 py-4 transition-colors hover:border-white/30">
        <span className="flex size-10 items-center justify-center rounded-md border border-line-strong bg-surface-2 text-white"><Wallet size={18} /></span>
        <span className="min-w-0 flex-1">
          <span className="block font-medium text-white">M-Pesa</span>
          <span className="block text-sm text-muted">Your paybill or till for customer payments. Guided setup with a KES 1 test.</span>
        </span>
        <ChevronRight size={18} className="text-muted transition-transform group-hover:translate-x-0.5 group-hover:text-white" />
      </Link>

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
          <AddonPicker value={addons} disabled={!canEdit} onChange={(v) => { setAddons(v); setSaved(false); }} />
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
    </div>
  );
}
