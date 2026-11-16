"use client";

import { useEffect, useState } from "react";

import { Alert, Button, SectionIntro, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { useSession } from "@/lib/session";

/** The signed-in person's own name and phone (not the business's). Shown in the menu, on tickets and notes. */
export function YourDetails() {
  const { user, reload } = useSession();
  const [name, setName] = useState(user.full_name);
  const [phone, setPhone] = useState(user.phone);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [err, setErr] = useState("");
  const [saved, setSaved] = useState(false);
  const [busy, setBusy] = useState(false);
  useEffect(() => { setName(user.full_name); setPhone(user.phone); }, [user]);

  const local = (p: string) => p.replace(/^\+254/, "0");
  const dirty = name.trim() !== user.full_name || (phone.trim() !== user.phone && phone.trim() !== local(user.phone));

  async function save(e: React.FormEvent) {
    e.preventDefault();
    setBusy(true); setErr(""); setErrors({}); setSaved(false);
    const body: Record<string, string> = {};
    if (name.trim() !== user.full_name) body.full_name = name.trim();
    if (phone.trim() !== user.phone && phone.trim() !== local(user.phone)) body.phone = phone.trim();
    try {
      await api("/auth/me", { method: "PATCH", body });
      await reload();
      setSaved(true);
    } catch (e2) {
      if (e2 instanceof ApiError) { const f = e2.fieldErrors(); setErrors(f); if (!Object.keys(f).length) setErr(e2.message); }
      else setErr("Couldn't reach Syltech. Check your connection and try again.");
    } finally { setBusy(false); }
  }

  return (
    <section id="you" className="mb-8 scroll-mt-6">
      <SectionIntro title="Your details" body="Your own name and phone, as your team sees them on tickets and notes. Your sign-in email stays the same." />
      <form onSubmit={save} className="panel flex flex-col gap-5 px-6 py-6" noValidate>
        {err && <Alert>{err}</Alert>}
        {saved && !dirty && <Alert tone="teal">Saved.</Alert>}
        <div className="grid gap-5 sm:grid-cols-2">
          <TextField label="Your name" autoComplete="name" maxLength={150} value={name}
            onChange={(e) => { setName(e.target.value); setSaved(false); }} error={errors.full_name} />
          <TextField label="Your phone" type="tel" autoComplete="tel" placeholder="0712 345 678" value={local(phone)}
            onChange={(e) => { setPhone(e.target.value); setSaved(false); }} error={errors.phone} hint="Optional." />
        </div>
        <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-5">
          <p className="truncate text-sm text-muted">Signed in as {user.email}</p>
          <Button type="submit" loading={busy} disabled={!dirty || name.trim().length < 2}>Save my details</Button>
        </div>
      </form>
    </section>
  );
}
