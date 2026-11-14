"use client";

import { useState } from "react";
import { FlaskConical, Radio, TriangleAlert } from "lucide-react";

import { Alert, Button, cx, SectionIntro, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";

type GatewayId = "mpesa" | "kopokopo";
type GatewayMode = { mode: "dev" | "prod"; test_charge: number; changed_at: string | null; changed_by: string };
type Modes = Record<GatewayId, GatewayMode>;
const NAMES: Record<GatewayId, string> = { mpesa: "M-Pesa (Safaricom)", kopokopo: "Kopo Kopo" };

export default function AdvancedSettingsPage() {
  const { data, error, setData } = usePoll(() => api<Modes>("/platform/security/payment-mode"), 60000, [], "payment-mode");
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading" />;
  return (
    <div>
      <SectionIntro title="Advanced" body="Settings that change how real money moves. Read each one carefully." />
      <section className="rounded-md border border-led-red/40">
        <header className="flex items-center gap-2.5 border-b border-led-red/40 bg-red-soft/40 px-6 py-3.5">
          <TriangleAlert size={18} className="text-led-red" />
          <h2 className="font-medium text-white">Danger zone</h2>
        </header>
        <div className="divide-y divide-line">
          {(Object.keys(NAMES) as GatewayId[]).map((g) => (
            <ModeCard key={g + data[g].mode + data[g].test_charge} gateway={g} m={data[g]} onSaved={setData} />
          ))}
        </div>
      </section>
    </div>
  );
}

function ModeCard({ gateway, m, onSaved }: { gateway: GatewayId; m: GatewayMode; onSaved: (d: Modes) => void }) {
  const isDev = m.mode === "dev";
  const target = isDev ? "prod" : "dev";
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [charge, setCharge] = useState(String(m.test_charge));
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");

  async function submit(nextMode: "dev" | "prod", confirm = "") {
    setBusy(true);
    setErr("");
    try {
      onSaved(await api<Modes>("/platform/security/payment-mode", {
        method: "PUT", body: { gateway, mode: nextMode, confirm, test_charge: Number(charge) || 1 },
      }));
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
      setBusy(false);
    }
  }

  return (
    <div className="flex flex-col gap-4 px-6 py-6">
      <div className="flex flex-wrap items-start justify-between gap-4">
        <div className="flex items-start gap-3">
          {isDev ? <FlaskConical size={20} className="mt-0.5 text-led-amber" /> : <Radio size={20} className="mt-0.5 text-led-green" />}
          <div>
            <h3 className="font-medium text-white">{NAMES[gateway]} payment mode</h3>
            <p className="mt-0.5 text-sm text-ink-2">
              Now: <span className={cx("font-mono", isDev ? "text-led-amber" : "text-led-green")}>{isDev ? "DEV" : "PROD"}</span>
              {" · "}{isDev ? `every prompt charges KES ${m.test_charge}; bills keep the real amount` : "prompts charge the real amount"}
              {m.changed_by && <span className="text-muted"> · changed by {m.changed_by}</span>}
            </p>
          </div>
        </div>
        {!open && <Button variant={isDev ? "secondary" : "danger"} onClick={() => setOpen(true)}>Switch to {target.toUpperCase()}</Button>}
      </div>

      <div className="rounded-md border border-line bg-black/40 px-4 py-3 text-sm text-ink-2">
        {isDev ? (
          <>
            <p className="font-medium text-led-amber">Risk while in DEV</p>
            <p className="mt-1">Anyone paying through {NAMES[gateway]}, including real customers, is charged only KES {m.test_charge} but gets the full product: a KES 600 bill is marked paid. Use DEV only for testing, before real customers or ISPs pay. Switch to PROD before going live.</p>
          </>
        ) : (
          <>
            <p className="font-medium text-led-green">Risk if you switch to DEV</p>
            <p className="mt-1">From the next payment, everyone paying through {NAMES[gateway]} is charged KES {m.test_charge} instead of the real amount, and is still given the full product. ISPs and customers would get service almost free until you switch back. Payments already made are not affected.</p>
          </>
        )}
      </div>

      <div className="flex flex-wrap items-end gap-3">
        <TextField label="Test charge in DEV (KES)" inputMode="numeric" className="w-48" value={charge}
          onChange={(e) => setCharge(e.target.value.replace(/\D/g, ""))}
          hint={gateway === "mpesa" ? "M-Pesa accepts prompts from KES 1." : "Kopo Kopo's minimum isn't published; raise this if KES 1 is refused."} />
        {Number(charge) !== m.test_charge && !open && <Button variant="secondary" loading={busy} onClick={() => submit(m.mode)}>Save test charge</Button>}
      </div>

      {open && (
        <div className="rounded-md border border-led-red/40 px-4 py-4">
          <p className="text-sm text-white">Type <span className="font-mono text-led-amber">{target}</span> to switch {NAMES[gateway]} to {target.toUpperCase()}.</p>
          {err && <div className="mt-3"><Alert>{err}</Alert></div>}
          <div className="mt-3 flex flex-wrap items-end gap-3">
            <TextField label="Confirmation" autoComplete="off" spellCheck={false} className="w-48" value={typed} onChange={(e) => setTyped(e.target.value)} placeholder={target} autoFocus />
            <Button variant="danger" loading={busy} disabled={typed.trim().toLowerCase() !== target} onClick={() => submit(target, typed)}>
              Switch to {target.toUpperCase()}
            </Button>
            <Button variant="ghost" onClick={() => { setOpen(false); setTyped(""); setErr(""); }}>Cancel</Button>
          </div>
        </div>
      )}
    </div>
  );
}
