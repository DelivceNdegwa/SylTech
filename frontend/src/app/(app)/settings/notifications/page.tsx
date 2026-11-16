"use client";

import { useState } from "react";

import { Alert, SectionIntro, Spinner, Toggle } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";

type Prefs = { events: { key: string; label: string; who: string; email: boolean }[]; customer_email: boolean };

export default function NotificationsPage() {
  const { data, setData } = usePoll(() => api<Prefs>("/notifications/prefs"), 600_000, [], "notify-prefs");
  const [busy, setBusy] = useState<string | null>(null);
  const [err, setErr] = useState("");
  if (!data) return <Spinner label="Loading" />;
  async function set(key: string, on: boolean) {
    setBusy(key); setErr("");
    try { setData(await api<Prefs>("/notifications/prefs", { method: "PUT", body: { email: { [key]: on } } })); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(null); }
  }
  return (
    <div className="flex max-w-2xl flex-col gap-4">
      <SectionIntro title="Notifications" body="Every alert appears in the bell. Choose which ones also come by email, and to whom. Text alerts for critical outages are under SMS." />
      {err && <Alert>{err}</Alert>}
      <section data-tour="notify-email" className="panel divide-y divide-line">
        <h2 className="px-5 py-3 label-mono">Email to your team</h2>
        {data.events.map((e) => (
          <div key={e.key} className="px-5 py-3.5">
            <Toggle checked={e.email} disabled={busy === e.key} onChange={(v) => set(e.key, v)} label={e.label} hint={`Goes to: ${e.who}.`} />
          </div>
        ))}
      </section>
      <section className="panel px-5 py-4">
        <Toggle checked={data.customer_email} disabled={busy === "customer_email"} onChange={(v) => set("customer_email", v)}
          label="Email customers too"
          hint="Customers with an email address get the payment receipt, the expiry reminder and the package-ended message by email as well, in the words you set under SMS → Messages. Free." />
      </section>
    </div>
  );
}
