"use client";

/**
 * Setting an ISP up for them, step by step: business → router → payments → packages → live. Staff work on the
 * ISP's own routes ("assist": their platform session + X-Assist-ISP), so it's the same setup the ISP would do,
 * and every change shows in the ISP's activity as made via Syltech.
 */
import Link from "next/link";
import { useCallback, useEffect, useRef, useState, type FormEvent } from "react";
import { ArrowLeft, ArrowRight, Check, Copy, ExternalLink, Plus, RefreshCw, Send } from "lucide-react";

import { Mascot } from "@/components/guide/mascot";
import { PaymentSettings } from "@/components/payment-settings";
import { ScriptBox } from "@/components/script-box";
import { Cheer, StageChecks, StepRail } from "@/components/setup-journey";
import { Alert, Button, cx, Led, Segmented, Spinner, TextField } from "@/components/ui";
import { api, ApiError, setAssist } from "@/lib/api";
import { STATUS_LABEL, STATUS_LED } from "@/lib/routers";
import { STAGE_COPY, type SetupProgress, type SetupRouter, type StageKey } from "@/lib/setup";
import { usePathParam } from "@/lib/route-param";

type IspSetup = SetupProgress & {
  isp: { id: string; name: string; slug: string; owner: string; owner_email: string; phone: string; status: string };
};

export default function OnboardISPPage() {
  const id = usePathParam("/platform/isps/");
  const [ready, setReady] = useState(false);
  const [setup, setSetup] = useState<IspSetup | null>(null);
  const [err, setErr] = useState("");
  const [active, setActive] = useState<StageKey | null>(null);
  const [cheer, setCheer] = useState<StageKey | null>(null);
  const prev = useRef<IspSetup | null>(null);

  // Children call the ISP's routes: turn assist on before they mount, off when leaving.
  useEffect(() => {
    setAssist(id);
    setReady(true);
    return () => setAssist(null);
  }, [id]);

  const load = useCallback(() => {
    api<IspSetup>(`/platform/isps/${id}/setup`).then((s) => {
      const before = prev.current;
      if (before) {
        const finished = s.stages.find((st) => st.done && !before.stages.find((b) => b.key === st.key)?.done);
        if (finished) setCheer(finished.key);
      }
      prev.current = s;
      setSetup(s);
      setActive((a) => a ?? s.current ?? "live");
    }).catch((e) => setErr(e instanceof ApiError ? e.message : "Couldn't load this ISP."));
  }, [id]);
  useEffect(() => {
    load();
    const t = setInterval(() => { if (document.visibilityState === "visible") load(); }, 5000);
    return () => clearInterval(t);
  }, [load]);

  if (err) return <Alert>{err}</Alert>;
  if (!setup || !active || !ready) return <Spinner label="Loading the setup" />;
  const stage = setup.stages.find((s) => s.key === active)!;
  const idx = setup.stages.indexOf(stage);
  const copy = STAGE_COPY[active];
  const go = (k: StageKey) => { setCheer(null); setActive(k); window.scrollTo({ top: 0, behavior: "smooth" }); };

  return (
    <div className="mx-auto flex max-w-4xl flex-col gap-5">
      <Link href="/platform/isps" className="inline-flex items-center gap-1.5 self-start text-sm text-ink-2 hover:text-ink"><ArrowLeft size={15} /> ISPs</Link>
      <header className="flex flex-wrap items-end justify-between gap-3">
        <div>
          <p className="label-mono text-muted">Setting up</p>
          <h1 className="mt-1 text-2xl font-semibold text-ink">{setup.isp.name}</h1>
          <p className="mt-1 text-sm text-ink-2">{setup.isp.owner} · {setup.isp.owner_email} · {setup.isp.phone}</p>
        </div>
        {setup.complete && <span className="inline-flex items-center gap-1.5 text-sm text-led-green"><Check size={16} /> Live</span>}
      </header>

      <section className="panel px-5 py-5"><StepRail progress={setup} active={active} onPick={go} /></section>

      {cheer ? (
        <section className="panel guide-root px-5 py-6">
          <Cheer stage={cheer} progress={setup} who="staff" onClose={() => setCheer(null)}
            onNext={setup.current ? () => go(setup.current!) : undefined} />
        </section>
      ) : (
        <section key={active} className="panel guide-pop flex flex-col gap-5 px-5 py-5 sm:px-6">
          <div className="flex gap-4">
            <Mascot mood={stage.done ? "cheer" : copy.mood} size={72} className="shrink-0" />
            <div className="min-w-0 flex-1">
              <h2 className="text-lg font-semibold text-ink">{idx + 1}. {stage.title}{stage.done && <span className="ml-2 text-sm font-normal text-led-green">done</span>}</h2>
              <p className="mt-1 text-sm text-ink-2">{copy.staff}</p>
              <div className="mt-3"><StageChecks stage={stage} /></div>
            </div>
          </div>
          <div className="border-t border-line pt-5">
            {active === "business" && <BusinessStep setup={setup} />}
            {active === "router" && <RouterStep routers={setup.routers} onChange={load} />}
            {active === "payments" && <PaymentSettings base="/isp/payments" who="isp" canEdit cacheKey={`payments:assist:${id}`} />}
            {active === "packages" && <PackagesStep onChange={load} />}
            {active === "live" && <LiveStep setup={setup} />}
          </div>
        </section>
      )}

      {!setup.complete && <Handover setup={setup} />}

      <div className="flex flex-wrap items-center justify-between gap-3">
        <Button variant="secondary" disabled={idx === 0} onClick={() => go(setup.stages[idx - 1].key)}><ArrowLeft size={15} /> {idx > 0 ? setup.stages[idx - 1].title : "Back"}</Button>
        {idx < setup.total - 1 && (
          <Button variant={stage.done ? "primary" : "secondary"} onClick={() => go(setup.stages[idx + 1].key)}>
            {stage.done ? "Next" : "Skip for now"}: {setup.stages[idx + 1].title} <ArrowRight size={15} />
          </Button>
        )}
      </div>
    </div>
  );
}

/* ---- 1. business ---------------------------------------------------------------------------------------- */

function BusinessStep({ setup }: { setup: IspSetup }) {
  const joined = setup.stages[0].checks.find((c) => c.key === "joined")?.done;
  const [link, setLink] = useState("");
  const [copied, setCopied] = useState(false);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  async function reinvite() {
    setErr(""); setBusy(true);
    try {
      const { token } = await api<{ token: string }>(`/platform/isps/${setup.isp.id}/invite`, { method: "POST" });
      setLink(`${window.location.origin}/join?t=${encodeURIComponent(token)}`);
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't send it."); } finally { setBusy(false); }
  }
  if (joined) return <p className="text-sm text-ink-2">{setup.isp.owner} has signed in. Carry on with their router.</p>;
  return (
    <div className="flex flex-col gap-3">
      <p className="text-sm text-ink-2">They haven&rsquo;t chosen a password yet. You don&rsquo;t need to wait: set up their router, payments and packages now, and it&rsquo;s all there when they sign in.</p>
      {err && <Alert>{err}</Alert>}
      {link ? (
        <div className="flex items-center gap-2 rounded-lg border border-line bg-page px-3 py-2">
          <code className="min-w-0 flex-1 truncate text-sm text-ink">{link}</code>
          <Button variant="secondary" className="h-8 px-3" onClick={() => navigator.clipboard?.writeText(link).then(() => setCopied(true)).catch(() => {})}>
            {copied ? <Check size={15} /> : <Copy size={15} />} {copied ? "Copied" : "Copy"}
          </Button>
        </div>
      ) : (
        <div><Button variant="secondary" loading={busy} onClick={reinvite}>Send a new invitation</Button></div>
      )}
    </div>
  );
}

/* ---- 2. router ------------------------------------------------------------------------------------------ */

const MODES = [
  { value: "both", label: "Hotspot and PPPoE" },
  { value: "hotspot", label: "Hotspot" },
  { value: "pppoe", label: "PPPoE" },
] as const;

function RouterStep({ routers, onChange }: { routers: SetupRouter[]; onChange: () => void }) {
  const [adding, setAdding] = useState(routers.length === 0);
  const [name, setName] = useState("");
  const [site, setSite] = useState("");
  const [mode, setMode] = useState<(typeof MODES)[number]["value"]>("both");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);
  const [open, setOpen] = useState<string | null>(routers.find((r) => r.status === "pending")?.id ?? null);

  async function add(e: FormEvent) {
    e.preventDefault();
    setErrors({}); setFormError(""); setSaving(true);
    try {
      const r = await api<{ id: string }>("/routers", { method: "POST", body: { name: name.trim(), site: site.trim(), mode } });
      setAdding(false); setName(""); setSite(""); setOpen(r.id); onChange();
    } catch (err) {
      if (err instanceof ApiError) { const f = err.fieldErrors(); setErrors(f); if (!Object.keys(f).length) setFormError(err.message); }
      else setFormError("Couldn't reach Syltech.");
    } finally { setSaving(false); }
  }

  return (
    <div className="flex flex-col gap-4">
      {routers.map((r) => <RouterRow key={r.id} r={r} open={open === r.id} onToggle={() => setOpen(open === r.id ? null : r.id)} onChange={onChange} />)}
      {adding ? (
        <form onSubmit={add} className="flex flex-col gap-4 rounded-xl border border-line px-4 py-4" noValidate>
          <h3 className="font-medium text-ink">{routers.length ? "Add another router" : "Add their router"}</h3>
          {formError && <Alert tone={formError.includes("plan") ? "amber" : "red"}>{formError}</Alert>}
          <div className="grid gap-4 sm:grid-cols-2">
            <TextField label="Router name" placeholder="e.g. Kahawa West tower" value={name} onChange={(e) => setName(e.target.value)} error={errors.name} autoFocus />
            <TextField label="Area (optional)" placeholder="e.g. Kahawa West" value={site} onChange={(e) => setSite(e.target.value)} error={errors.site}
              hint="They can pin the exact spot on the map later." />
          </div>
          <Segmented label="Serves" value={mode} onChange={setMode} options={MODES.map((m) => ({ value: m.value, label: m.label }))} />
          <div className="flex flex-wrap gap-3">
            <Button type="submit" loading={saving} disabled={name.trim().length < 2}>Add router and get the script</Button>
            {routers.length > 0 && <Button type="button" variant="ghost" onClick={() => setAdding(false)}>Cancel</Button>}
          </div>
        </form>
      ) : (
        <div><Button variant="secondary" onClick={() => setAdding(true)}><Plus size={15} /> Add another router</Button></div>
      )}
    </div>
  );
}

const HOTSPOT_TEXT: Record<string, string> = {
  ready: "Hotspot ready", pending: "Setting up the hotspot…", failed: "Hotspot setup needs attention", skipped: "Hotspot skipped (a hotspot was already there)",
};

function RouterRow({ r, open, onToggle, onChange }: { r: SetupRouter; open: boolean; onToggle: () => void; onChange: () => void }) {
  const connected = r.status === "online" || r.status === "offline";
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function hotspot() {
    setErr(""); setBusy(true);
    try { await api(`/routers/${r.id}/hotspot`, { method: "POST" }); onChange(); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't start it."); } finally { setBusy(false); }
  }
  return (
    <div className="rounded-xl border border-line px-4 py-3.5">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex min-w-0 items-center gap-2.5">
          <span className="font-medium text-ink">{r.name}</span>
          <Led color={STATUS_LED[r.status as keyof typeof STATUS_LED] ?? "off"} blink={r.status === "connecting"}>
            {STATUS_LABEL[r.status as keyof typeof STATUS_LABEL] ?? r.status}
          </Led>
        </div>
        {!connected && <Button variant="ghost" className="h-8 text-sm" onClick={onToggle}>{open ? "Hide the script" : "Show the script"}</Button>}
      </div>
      {!connected && open && (
        <div className="mt-4 flex flex-col gap-3">
          <ol className="list-decimal pl-5 text-sm text-ink-2">
            <li>In Winbox or WebFig on their MikroTik, click <span className="text-ink">New Terminal</span>.</li>
            <li>Copy the script, paste it, press Enter. Or send it to the owner to paste.</li>
            <li>This page notices the router within seconds.</li>
          </ol>
          <ScriptBox routerId={r.id} />
          <p className="inline-flex items-center gap-2 text-sm text-ink-2" aria-live="polite">
            <span className="size-2 rounded-full bg-led-amber led-blink" /> Waiting for {r.name} to connect…
          </p>
        </div>
      )}
      {connected && r.mode !== "pppoe" && (
        <div className="mt-3 flex flex-wrap items-center gap-3 text-sm">
          <span className={cx(r.hotspot_state === "ready" ? "text-led-green" : r.hotspot_state === "failed" ? "text-danger-ink" : "text-ink-2")}>
            {HOTSPOT_TEXT[r.hotspot_state] ?? "Hotspot not set up yet"}
          </span>
          {r.hotspot_state !== "ready" && r.hotspot_state !== "pending" && (
            <Button variant="secondary" className="h-8 text-sm" loading={busy} onClick={hotspot}><RefreshCw size={14} /> {r.hotspot_state ? "Try again" : "Set up the hotspot"}</Button>
          )}
        </div>
      )}
      {err && <div className="mt-2"><Alert>{err}</Alert></div>}
    </div>
  );
}

/* ---- 4. packages ---------------------------------------------------------------------------------------- */

type Pkg = { id: string; name: string; kind: string; price: string; validity_value: number; validity_unit: string; bandwidth: { name: string } };
type Bw = { id: string; name: string; download_kbps: number; upload_kbps: number };

// Starting points staff can adjust before saving; the ISP sets its own prices.
const PRESETS = [
  { name: "1 hour", kind: "hotspot", value: 1, unit: "hours", mbps: 5 },
  { name: "1 day", kind: "hotspot", value: 1, unit: "days", mbps: 5 },
  { name: "1 week", kind: "hotspot", value: 7, unit: "days", mbps: 5 },
  { name: "Home 10 Mbps", kind: "pppoe", value: 1, unit: "months", mbps: 10 },
] as const;

function PackagesStep({ onChange }: { onChange: () => void }) {
  const [list, setList] = useState<Pkg[] | null>(null);
  const [form, setForm] = useState({ name: "", kind: "hotspot", value: "1", unit: "hours", mbps: "5", price: "" });
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);
  const refresh = useCallback(() => api<{ items: Pkg[] }>("/packages").then((d) => setList(d.items)).catch(() => setList([])), []);
  useEffect(() => { refresh(); }, [refresh]);
  const set = (k: keyof typeof form) => (v: string) => setForm((f) => ({ ...f, [k]: v }));

  async function save(e: FormEvent) {
    e.preventDefault();
    setErrors({}); setFormError(""); setSaving(true);
    try {
      const kbps = Math.round(Number(form.mbps) * 1000);
      const speeds = await api<Bw[]>("/bandwidths");
      const bw = speeds.find((b) => b.download_kbps === kbps && b.upload_kbps === kbps)
        ?? await api<Bw>("/bandwidths", { method: "POST", body: { name: `${form.mbps} Mbps`, download_kbps: kbps, upload_kbps: kbps } });
      await api("/packages", { method: "POST", body: {
        kind: form.kind, name: form.name.trim(), bandwidth_id: bw.id, price: form.price || "0",
        validity_value: Number(form.value), validity_unit: form.unit } });
      setForm((f) => ({ ...f, name: "", price: "" }));
      refresh(); onChange();
    } catch (err) {
      if (err instanceof ApiError) { const f = err.fieldErrors(); setErrors(f); if (!Object.keys(f).length) setFormError(err.message); }
      else setFormError("Couldn't reach Syltech.");
    } finally { setSaving(false); }
  }

  return (
    <div className="flex flex-col gap-5">
      {list === null ? <Spinner label="Loading packages" /> : list.length > 0 && (
        <ul className="flex flex-col divide-y divide-line rounded-xl border border-line">
          {list.map((p) => (
            <li key={p.id} className="flex flex-wrap items-center justify-between gap-2 px-4 py-2.5 text-sm">
              <span className="text-ink">{p.name} <span className="text-muted">· {p.kind === "pppoe" ? "PPPoE" : "Hotspot"} · {p.bandwidth.name} · {p.validity_value} {p.validity_unit}</span></span>
              <span className="font-mono text-ink">KES {Number(p.price)}</span>
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={save} className="flex flex-col gap-4 rounded-xl border border-line px-4 py-4" noValidate>
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="mr-2 font-medium text-ink">Add a package</h3>
          {PRESETS.map((p) => (
            <button key={p.name} type="button" className="rounded-md border border-line-strong px-2 py-0.5 text-xs text-ink-2 hover:border-ink/50 hover:text-ink"
              onClick={() => setForm((f) => ({ ...f, name: p.name, kind: p.kind, value: String(p.value), unit: p.unit, mbps: String(p.mbps) }))}>{p.name}</button>
          ))}
        </div>
        {formError && <Alert>{formError}</Alert>}
        <div className="grid gap-4 sm:grid-cols-3">
          <TextField label="Name" value={form.name} onChange={(e) => set("name")(e.target.value)} error={errors.name} placeholder="e.g. 1 hour" />
          <TextField label="Price (KES)" inputMode="numeric" value={form.price} onChange={(e) => set("price")(e.target.value.replace(/[^\d.]/g, ""))} error={errors.price}
            hint="Ask the owner what they charge." />
          <TextField label="Speed (Mbps)" inputMode="numeric" value={form.mbps} onChange={(e) => set("mbps")(e.target.value.replace(/[^\d.]/g, ""))} error={errors.download_kbps} />
        </div>
        <div className="flex flex-wrap items-end gap-4">
          <Segmented label="For" value={form.kind} onChange={set("kind")} options={[{ value: "hotspot", label: "Hotspot" }, { value: "pppoe", label: "PPPoE (home)" }]} />
          <TextField label="Lasts" className="w-24" inputMode="numeric" value={form.value} onChange={(e) => set("value")(e.target.value.replace(/\D/g, ""))} error={errors.validity_value} />
          <Segmented label="Unit" value={form.unit} onChange={set("unit")} options={["minutes", "hours", "days", "months"].map((u) => ({ value: u, label: u }))} />
        </div>
        <div>
          <Button type="submit" loading={saving} disabled={form.name.trim().length < 2 || !form.price || !Number(form.mbps) || !Number(form.value)}>Add package</Button>
        </div>
      </form>
    </div>
  );
}

/* ---- 5. live -------------------------------------------------------------------------------------------- */

function LiveStep({ setup }: { setup: IspSetup }) {
  const page = typeof window === "undefined" ? "" : `${window.location.origin}/portal/${setup.isp.slug}`;
  const [copied, setCopied] = useState(false);
  return (
    <div className="flex flex-col gap-4">
      <ul className="flex flex-col gap-2">
        {setup.listing.map((c) => (
          <li key={c.key} className={cx("flex items-start gap-2.5 text-sm", c.ok ? "text-ink" : "text-ink-2")}>
            {c.ok ? <Check size={16} className="mt-0.5 shrink-0 text-led-green" /> : <span className="mt-0.5 size-4 shrink-0 rounded-full border border-line-strong" />}
            {c.label}
          </li>
        ))}
      </ul>
      <div>
        <p className="text-sm font-medium text-ink">Their hotspot page</p>
        <div className="mt-2 flex items-center gap-2 rounded-lg border border-line bg-page px-3 py-2">
          <code className="min-w-0 flex-1 truncate text-sm text-ink">{page}</code>
          <Button variant="secondary" className="h-8 px-3" onClick={() => navigator.clipboard?.writeText(page).then(() => setCopied(true)).catch(() => {})}>
            {copied ? <Check size={15} /> : <Copy size={15} />} {copied ? "Copied" : "Copy"}
          </Button>
          <a href={page} target="_blank" rel="noopener noreferrer" className="grid size-8 place-items-center rounded-lg border border-line-strong text-ink-2 hover:text-ink" aria-label="Open the hotspot page"><ExternalLink size={15} /></a>
        </div>
        <p className="mt-1.5 text-xs text-muted">Its QR code is under Settings → QR codes in their dashboard.</p>
      </div>
    </div>
  );
}

/* ---- leaving the rest to the ISP ------------------------------------------------------------------------ */

/** The steps still missing, and a choice: carry on, or leave them to the ISP with a message (it arrives under
 *  their Syltech support requests, as an alert, and by email when email is set up). */
function Handover({ setup }: { setup: IspSetup }) {
  const left = setup.stages.filter((s) => !s.done);
  const [open, setOpen] = useState(false);
  const [message, setMessage] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [sent, setSent] = useState<number | null>(null);
  useEffect(() => {
    const done = setup.stages.filter((s) => s.done && s.key !== "business").map((s) => s.title.toLowerCase());
    setMessage(`Hi ${setup.isp.owner.split(" ")[0] || "there"}, ${done.length ? `we've set up your ${done.join(" and ")} on Syltech. ` : ""}`
      + `The remaining step${left.length === 1 ? " is" : "s are"} yours: ${left.map((s) => s.title.toLowerCase()).join(", ")}. `
      + "Sign in and the setup guide shows you where to continue. Reply here if you need help.");
    // only when opening the form
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);
  async function send() {
    setErr(""); setBusy(true);
    try { setSent((await api<{ ticket_id: number }>(`/platform/onboarding/${setup.isp.id}/handover`, { method: "POST", body: { message } })).ticket_id); setOpen(false); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't send it."); } finally { setBusy(false); }
  }
  return (
    <section data-tour="setup-handover" className="panel flex flex-col gap-3 px-5 py-4">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 className="font-medium text-ink">Still to do: {left.map((s) => s.title).join(", ")}</h3>
          <p className="mt-0.5 text-sm text-ink-2">Carry on here, or leave the rest to {setup.isp.name}. They pick up exactly where you stopped.</p>
        </div>
        {!open && <Button variant="secondary" onClick={() => setOpen(true)}><Send size={15} /> Leave the rest to them</Button>}
      </div>
      {sent && !open && (
        <p className="text-sm text-led-green" aria-live="polite">
          Sent. They&rsquo;ll find it under Tickets → Syltech support, as an alert, and by email; replies come to the <Link href={`/platform/inbox?t=${sent}` as never} className="underline underline-offset-2">inbox</Link>.
        </p>
      )}
      {open && (
        <div className="flex flex-col gap-3">
          <label className="flex flex-col gap-1.5">
            <span className="text-sm font-medium text-ink">Message to {setup.isp.owner}</span>
            <textarea value={message} onChange={(e) => setMessage(e.target.value)} rows={4} maxLength={2000}
              className="rounded-lg border border-line-strong bg-surface px-3 py-2 text-sm text-ink focus:border-teal focus:outline-none" />
            <span className="text-xs text-muted">The list of steps done and left is added below your message.</span>
          </label>
          {err && <Alert>{err}</Alert>}
          <div className="flex flex-wrap gap-3">
            <Button loading={busy} onClick={send} disabled={!message.trim()}><Send size={15} /> Send to {setup.isp.name}</Button>
            <Button variant="ghost" onClick={() => setOpen(false)}>Cancel</Button>
          </div>
        </div>
      )}
    </section>
  );
}
