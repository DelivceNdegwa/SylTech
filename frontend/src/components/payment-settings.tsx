"use client";

import { useEffect, useRef, useState, type FormEvent } from "react";
import { Check, CheckCircle2, Copy, KeyRound, Lock, PhoneCall, RefreshCw, ShieldCheck, TriangleAlert, XCircle } from "lucide-react";

import { Alert, Button, cx, Segmented, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { timeAgo, usePoll } from "@/lib/routers";

type GatewayId = "mpesa" | "kopokopo";
type Config = {
  configured: boolean;
  ready: boolean;
  environment: "sandbox" | "production";
  fields: Record<string, string>;
  secrets: Record<string, boolean>;
  secrets_set_at: string | null;
  secrets_set_by: string;
  last_test_at: string | null;
  last_test_ok: boolean | null;
  last_test_message: string;
  callback_ready: boolean;
  c2b_registered_at?: string | null;
  c2b_error?: string;
};
type Mode = { mode: "dev" | "prod"; charge: number };
type Overview = { gateway: GatewayId; modes: Record<GatewayId, Mode>; mpesa: Config; kopokopo: Config };
type Tx = {
  id: string; status: "queued" | "prompted" | "paid" | "failed"; receipt: string | null; failure_reason: string;
  amount: string; charged_amount: string | null; test_mode: boolean; phone: string;
};

const SECRET_LABEL: Record<string, string> = {
  consumer_key: "Consumer key", consumer_secret: "Consumer secret", passkey: "Passkey",
  client_id: "Client ID", client_secret: "Client secret", api_key: "API key",
};
const GATEWAYS: Record<GatewayId, { name: string; secrets: string[]; blurb: string; keysHelp: string }> = {
  mpesa: {
    name: "M-Pesa (Safaricom)",
    secrets: ["consumer_key", "consumer_secret", "passkey"],
    blurb: "Your own paybill or till, connected straight to Safaricom (Daraja). No middleman fees.",
    keysHelp: "From your app on developer.safaricom.co.ke (My Apps). The passkey comes from Safaricom when you go live; the sandbox one is public.",
  },
  kopokopo: {
    name: "Kopo Kopo",
    secrets: ["client_id", "client_secret", "api_key"],
    blurb: "If you already collect with Kopo Kopo. Easier to get going; Kopo Kopo charges its own fees.",
    keysHelp: "From your Kopo Kopo dashboard: Settings → API / Applications. Use sandbox keys from sandbox.kopokopo.com while testing.",
  },
};
const SANDBOX = { shortcode: "174379", passkey: "bfb279f9aa9bdbcf158e97dd71a467cd2e0c893059b10f78e6b72ada1ed2c919" };
const emptyKeys = (g: GatewayId) => Object.fromEntries(GATEWAYS[g].secrets.map((k) => [k, ""])) as Record<string, string>;

/**
 * Payment settings: pick a gateway (M-Pesa direct or Kopo Kopo), set it up, test it. `base` is
 * "/isp/payments" (an ISP's own account) or "/platform/payments" (Syltech's). Keys are write-only:
 * shown once right after saving, then only "sealed".
 */
export function PaymentSettings({ base, who, canEdit }: { base: string; who: "isp" | "platform"; canEdit: boolean }) {
  const { data, error, setData, refresh } = usePoll(() => api<Overview>(base), 600000, [base], `payments:${base}`);
  const [open, setOpen] = useState<GatewayId | null>(null);
  // Lives here, not in <Setup>: saving re-keys <Setup>, and the one-time reveal must survive that.
  const [revealOnce, setRevealOnce] = useState<null | Record<string, string>>(null);
  const [choosing, setChoosing] = useState(false);
  const [err, setErr] = useState("");
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading payment settings" />;
  const shown: GatewayId = open ?? data.gateway;

  async function use(g: GatewayId) {
    setChoosing(true);
    setErr("");
    try {
      setData(await api<Overview>(`${base}/gateway`, { method: "PUT", body: { gateway: g } }));
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setChoosing(false);
    }
  }

  return (
    <div className="flex flex-col gap-4">
      {err && <Alert>{err}</Alert>}
      <div className="grid gap-1.5 sm:grid-cols-2" role="tablist" aria-label="Payment gateway">
        {(Object.keys(GATEWAYS) as GatewayId[]).map((g) => {
          const c = data[g];
          const inUse = data.gateway === g && c.ready;
          const dev = data.modes[g]?.mode === "dev";
          return (
            <button key={g} role="tab" aria-selected={shown === g} onClick={() => setOpen(g)}
              className={cx("panel flex flex-col items-start gap-2 px-5 py-4 text-left transition-colors",
                shown === g ? "border-ink/60!" : "hover:border-ink/25")}>
              <span className="flex w-full items-center justify-between gap-3">
                <span className="font-medium text-ink">{GATEWAYS[g].name}</span>
                <span className={cx("label-mono", inUse ? "text-led-green" : c.ready ? "text-ink-2" : "text-muted")}>
                  {inUse ? "in use" : c.ready ? "ready" : c.configured ? "incomplete" : "not set up"}
                </span>
              </span>
              <span className="text-sm text-muted">{GATEWAYS[g].blurb}</span>
              {dev && <span className="rounded border border-led-amber/40 bg-amber-soft px-1.5 py-0.5 font-mono text-[11px] text-warn-ink">TEST MODE · prompts charge KES {data.modes[g].charge}</span>}
            </button>
          );
        })}
      </div>
      {data[shown].ready && data.gateway !== shown && canEdit && (
        <div className="panel flex flex-wrap items-center justify-between gap-3 px-5 py-3.5">
          <span className="text-sm text-ink-2">{GATEWAYS[shown].name} is ready. Customers currently pay with {GATEWAYS[data.gateway].name}.</span>
          <Button loading={choosing} onClick={() => use(shown)}>Use {GATEWAYS[shown].name} for payments</Button>
        </div>
      )}
      {revealOnce && <RevealOnce values={revealOnce} onDone={() => setRevealOnce(null)} />}
      <Setup key={`${shown}:${String(data[shown].secrets_set_at)}`} gateway={shown} cfg={data[shown]} base={base} who={who}
        canEdit={canEdit} onSaved={() => refresh()} onKeysSaved={setRevealOnce} mode={data.modes[shown]} />
      {who === "isp" && shown === "mpesa" && data.gateway === "mpesa" && data.mpesa.ready && (
        <Paybill cfg={data.mpesa} canEdit={canEdit} onDone={(c) => setData({ ...data, mpesa: c })} />
      )}
    </div>
  );
}

function Setup({ gateway, cfg, base, who, canEdit, onSaved, onKeysSaved, mode }: {
  gateway: GatewayId; cfg: Config; base: string; who: "isp" | "platform"; canEdit: boolean;
  onSaved: () => void; onKeysSaved: (keys: Record<string, string>) => void; mode?: Mode;
}) {
  const g = GATEWAYS[gateway];
  const [env, setEnv] = useState(cfg.environment);
  const [kind, setKind] = useState(cfg.fields.kind ?? "paybill");
  const [shortcode, setShortcode] = useState(cfg.fields.shortcode ?? "");
  const [till, setTill] = useState(cfg.fields.till_number ?? "");
  const [label, setLabel] = useState(cfg.fields.account_label ?? "");
  const sealed = g.secrets.every((k) => cfg.secrets[k]);
  const [replacing, setReplacing] = useState(!sealed);
  const [keys, setKeys] = useState(emptyKeys(gateway));
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);

  const envChanged = cfg.configured && env !== cfg.environment;
  const needKeys = replacing || envChanged || !sealed;
  const fields: Record<string, string> = gateway === "mpesa"
    ? { kind, shortcode: shortcode.trim(), till_number: kind === "till" ? till.trim() : "", account_label: label.trim() }
    : { till_number: till.trim() };
  const dirty = !cfg.configured || envChanged || Object.entries(fields).some(([k, v]) => (cfg.fields[k] ?? "") !== v) || Object.values(keys).some(Boolean);
  const canSave = gateway === "mpesa" ? !!shortcode : !!till;

  async function save(e: FormEvent) {
    e.preventDefault();
    setErrors({});
    setFormError("");
    setSaving(true);
    const sent = needKeys ? keys : emptyKeys(gateway);
    try {
      await api<Config>(`${base}/${gateway}`, { method: "PUT", body: { environment: env, ...fields, ...sent } });
      if (Object.values(sent).some(Boolean)) onKeysSaved({ ...sent });
      setKeys(emptyKeys(gateway));
      setReplacing(false);
      onSaved();
    } catch (err) {
      if (err instanceof ApiError) {
        const f = err.fieldErrors();
        setErrors(f);
        setFormError(f.non_field ?? err.message);
      } else setFormError("Couldn't reach Syltech. Check your connection and try again.");
    } finally {
      setSaving(false);
    }
  }

  return (
    <div className="flex flex-col gap-4">
      <Readiness cfg={cfg} name={g.name} />

      <form onSubmit={save} className="panel flex flex-col gap-0" noValidate>
        {formError && <div className="px-6 pt-6"><Alert>{formError}</Alert></div>}

        <Step n={1} title="Where the money goes" body={who === "isp"
          ? "Your own account. Customer payments land there directly; Syltech never holds your money."
          : "Syltech's account. ISPs' monthly payments land here."}>
          <div className="flex flex-wrap gap-3">
            <Segmented label="Environment" value={env} disabled={!canEdit} onChange={setEnv}
              options={[{ value: "sandbox", label: "Sandbox (testing)" }, { value: "production", label: "Live" }]} />
            {gateway === "mpesa" && (
              <Segmented label="Account type" value={kind} disabled={!canEdit} onChange={setKind}
                options={[{ value: "paybill", label: "Paybill" }, { value: "till", label: "Till (Buy Goods)" }]} />
            )}
          </div>
          {gateway === "mpesa" && env === "sandbox" && canEdit && (
            <button type="button" className="self-start text-sm text-ink-2 underline decoration-dotted underline-offset-4 hover:text-ink"
              onClick={() => { setShortcode(SANDBOX.shortcode); setKind("paybill"); setKeys((k) => ({ ...k, passkey: SANDBOX.passkey })); setReplacing(true); }}>
              Fill in Safaricom&rsquo;s public sandbox shortcode and passkey
            </button>
          )}
          {envChanged && <Alert tone="amber">Live and sandbox use different keys. Enter the {env === "production" ? "live" : "sandbox"} keys below.</Alert>}
          {gateway === "mpesa" ? (
            <div className="grid gap-4 sm:grid-cols-3">
              <TextField label={kind === "paybill" ? "Paybill number" : "Store / head-office number"} inputMode="numeric" disabled={!canEdit}
                value={shortcode} onChange={(e) => setShortcode(e.target.value.replace(/\D/g, ""))} error={errors.shortcode}
                hint={kind === "paybill" ? "Also your API shortcode." : "The shortcode from Daraja (often not the till)."} />
              {kind === "till" && (
                <TextField label="Till number" inputMode="numeric" disabled={!canEdit} value={till}
                  onChange={(e) => setTill(e.target.value.replace(/\D/g, ""))} error={errors.till_number ?? errors.non_field} hint="What customers pay to." />
              )}
              {kind === "paybill" && (
                <TextField label="Account name on the prompt" disabled={!canEdit} maxLength={12} value={label}
                  onChange={(e) => setLabel(e.target.value)} error={errors.account_label} hint="Optional, up to 12 characters." placeholder={who === "isp" ? "e.g. KahawaNet" : "Syltech"} />
              )}
            </div>
          ) : (
            <TextField label="Kopo Kopo till / online payments number" className="max-w-xs" disabled={!canEdit} value={till}
              onChange={(e) => setTill(e.target.value.toUpperCase().replace(/[^K0-9]/g, ""))} error={errors.till_number}
              placeholder="K000000" hint="Online payments accounts start with K." />
          )}
        </Step>

        <Step n={2} title={`${g.name} API keys`} body={g.keysHelp}>
          {!needKeys ? (
            <SealedVault cfg={cfg} names={g.secrets} canEdit={canEdit} onReplace={() => setReplacing(true)} />
          ) : (
            <div className="flex flex-col gap-4">
              <div className="flex items-start gap-3 rounded-md border border-line bg-black/40 px-4 py-3 text-sm text-ink-2">
                <ShieldCheck size={18} className="mt-0.5 shrink-0 text-led-green" />
                <p>Keys are encrypted with {who === "isp" ? "your business's own key" : "Syltech's own key"} before they are stored, and are never shown again after you save, not even to you or Syltech staff. They are only unlocked in memory at the moment a payment is made.</p>
              </div>
              <div className="grid gap-4 sm:grid-cols-3">
                {g.secrets.map((k) => (
                  <TextField key={k} label={SECRET_LABEL[k]} type="password" autoComplete="off" spellCheck={false} disabled={!canEdit}
                    value={keys[k]} onChange={(e) => setKeys((v) => ({ ...v, [k]: e.target.value }))} error={errors[k]}
                    placeholder={cfg.secrets[k] && !envChanged ? "Leave empty to keep" : ""} />
                ))}
              </div>
              {sealed && !envChanged && (
                <button type="button" className="self-start text-sm text-ink-2 hover:text-ink" onClick={() => { setReplacing(false); setKeys(emptyKeys(gateway)); }}>
                  Keep the sealed keys
                </button>
              )}
            </div>
          )}
        </Step>

        {canEdit && (
          <div className="flex items-center justify-between gap-3 border-t border-line px-6 py-4">
            <p className="text-sm text-muted">{cfg.configured ? "Changes apply to the next payment." : "You can test before anyone pays."}</p>
            <Button type="submit" loading={saving} disabled={!dirty || !canSave}>{cfg.configured ? "Save changes" : "Save and seal keys"}</Button>
          </div>
        )}
      </form>

      {cfg.configured && <TestPanel cfg={cfg} base={base} gateway={gateway} canEdit={canEdit} onTested={onSaved} mode={mode} />}
    </div>
  );
}

function Step({ n, title, body, children }: { n: number; title: string; body: string; children: React.ReactNode }) {
  return (
    <section className="flex flex-col gap-4 border-b border-line px-6 py-6 last:border-b-0 sm:flex-row sm:gap-8">
      <div className="sm:w-60 sm:shrink-0">
        <p className="label-mono">Step {n}</p>
        <h3 className="mt-1 font-medium text-ink">{title}</h3>
        <p className="mt-1 text-sm text-muted">{body}</p>
      </div>
      <div className="flex min-w-0 flex-1 flex-col gap-4">{children}</div>
    </section>
  );
}

function Readiness({ cfg, name }: { cfg: Config; name: string }) {
  const sealed = Object.values(cfg.secrets).length > 0 && Object.values(cfg.secrets).every(Boolean);
  const items = [
    { ok: cfg.configured, label: "Account details" },
    { ok: sealed, label: "Keys sealed" },
    { ok: cfg.last_test_ok === true, warn: cfg.last_test_ok === false, label: "Connection tested" },
    { ok: cfg.callback_ready, warn: !cfg.callback_ready, label: "Payment confirmations" },
  ];
  return (
    <div className="panel flex flex-wrap items-center gap-x-6 gap-y-2 px-5 py-3.5">
      <span className={cx("text-sm font-medium", cfg.ready && cfg.last_test_ok ? "text-led-green" : "text-ink")}>
        {name}: {cfg.ready && cfg.last_test_ok ? "ready to take payments" : cfg.ready ? "saved, test it next" : "not set up yet"}
        {cfg.configured && <span className="ml-2 font-mono text-xs text-muted">{cfg.environment === "production" ? "LIVE" : "SANDBOX"}</span>}
      </span>
      <ol className="flex flex-wrap gap-x-5 gap-y-1.5 text-sm">
        {items.map((i) => (
          <li key={i.label} className={cx("inline-flex items-center gap-1.5", i.ok ? "text-ink" : i.warn ? "text-led-amber" : "text-muted")}>
            {i.ok ? <CheckCircle2 size={15} className="text-led-green" /> : i.warn ? <TriangleAlert size={15} /> : <span className="size-3.5 rounded-full border border-line-strong" />}
            {i.label}
          </li>
        ))}
      </ol>
    </div>
  );
}

/** Keys exist but are never sent back: show that they're there, sealed, without any value. */
function SealedVault({ cfg, names, canEdit, onReplace }: { cfg: Config; names: string[]; canEdit: boolean; onReplace: () => void }) {
  return (
    <div className="rounded-md border border-line bg-black/40">
      <ul className="divide-y divide-line">
        {names.map((k, i) => (
          <li key={k} className="flex items-center gap-3 px-4 py-3">
            <span className="flex size-8 items-center justify-center rounded-md border border-line-strong bg-surface-2 text-led-green">
              <Lock size={15} />
            </span>
            <span className="min-w-0 flex-1">
              <span className="block text-sm text-ink">{SECRET_LABEL[k]}</span>
              <span className="sealed-dots block font-mono text-xs tracking-[0.3em] text-muted" style={{ animationDelay: `${i * 180}ms` }} aria-hidden>
                ••••••••••••••••
              </span>
            </span>
            <span className="label-mono text-led-green">sealed</span>
          </li>
        ))}
      </ul>
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line px-4 py-3 text-sm text-muted">
        <span className="inline-flex items-center gap-2">
          <KeyRound size={14} /> Encrypted{cfg.secrets_set_at ? ` ${new Date(cfg.secrets_set_at).toLocaleDateString("en-KE", { day: "numeric", month: "short", year: "numeric" })}` : ""}
          {cfg.secrets_set_by && ` by ${cfg.secrets_set_by}`}. Values can&rsquo;t be viewed, only replaced.
        </span>
        {canEdit && <Button type="button" variant="secondary" className="h-8 px-3" onClick={onReplace}>Replace keys</Button>}
      </div>
    </div>
  );
}

/** Shown once, right after saving: the only time the keys are visible. */
function RevealOnce({ values, onDone }: { values: Record<string, string>; onDone: () => void }) {
  const [ack, setAck] = useState(false);
  const [copied, setCopied] = useState<string | null>(null);
  const entries = Object.entries(values).filter(([, v]) => v);
  async function copy(k: string, v: string) {
    try {
      await navigator.clipboard.writeText(v);
      setCopied(k);
      setTimeout(() => setCopied(null), 1500);
    } catch {
      /* clipboard blocked: the value is still selectable */
    }
  }
  return (
    <section role="alertdialog" aria-labelledby="reveal-title" className="panel border-led-amber/50! bg-amber-soft/40 px-5 py-5">
      <div className="flex items-start gap-3">
        <TriangleAlert size={20} className="mt-0.5 shrink-0 text-led-amber" />
        <div className="min-w-0 flex-1">
          <h3 id="reveal-title" className="font-medium text-ink">Save these keys somewhere secure now</h3>
          <p className="mt-1 text-sm text-ink-2">
            They are sealed and won&rsquo;t be shown again, by Syltech or anyone else. Keep them in a password manager. If they&rsquo;re lost, create new ones on the Safaricom portal and replace them here.
          </p>
          <ul className="mt-4 flex flex-col gap-2">
            {entries.map(([k, v]) => (
              <li key={k} className="flex items-center gap-3 rounded-md border border-line bg-page px-3 py-2">
                <span className="w-32 shrink-0 text-sm text-muted">{SECRET_LABEL[k]}</span>
                <code className="min-w-0 flex-1 truncate font-mono text-sm text-ink select-all">{v}</code>
                <Button type="button" variant="ghost" className="h-8 px-2" onClick={() => copy(k, v)} aria-label={`Copy ${SECRET_LABEL[k]}`}>
                  {copied === k ? <Check size={15} className="text-led-green" /> : <Copy size={15} />}
                </Button>
              </li>
            ))}
          </ul>
          <label className="mt-4 flex items-center gap-2.5 text-sm text-ink">
            <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} className="size-4 accent-white" />
            I&rsquo;ve stored these somewhere safe
          </label>
          <Button className="mt-3" disabled={!ack} onClick={onDone}>Seal and hide</Button>
        </div>
      </div>
    </section>
  );
}

function TestPanel({ cfg, base, gateway, canEdit, onTested, mode }: {
  cfg: Config; base: string; gateway: GatewayId; canEdit: boolean; onTested: () => void; mode?: Mode;
}) {
  const [testing, setTesting] = useState(false);
  const [err, setErr] = useState("");
  const [phone, setPhone] = useState("");
  const [tx, setTx] = useState<Tx | null>(null);
  const [sending, setSending] = useState(false);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => () => { if (timer.current) clearTimeout(timer.current); }, []);

  async function testConnection() {
    setTesting(true);
    setErr("");
    try {
      await api<Config>(`${base}/${gateway}/test-connection`, { method: "POST" });
      onTested();
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setTesting(false);
    }
  }

  function follow(id: string, n = 0) {
    timer.current = setTimeout(async () => {
      try {
        const t = await api<Tx>(`${base}/transactions/${id}`);
        setTx(t);
        if ((t.status === "queued" || t.status === "prompted") && n < 60) follow(id, n + 1);
      } catch {
        if (n < 60) follow(id, n + 1);
      }
    }, n < 10 ? 1500 : 4000);
  }

  async function sendPrompt(e: FormEvent) {
    e.preventDefault();
    setSending(true);
    setErr("");
    try {
      const t = await api<Tx>(`${base}/${gateway}/test-payment`, { method: "POST", body: { phone } });
      setTx(t);
      follow(t.id);
    } catch (e2) {
      setErr(e2 instanceof ApiError ? e2.message : "Couldn't reach Syltech.");
    } finally {
      setSending(false);
    }
  }

  return (
    <section className="panel flex flex-col gap-0">
      <Step n={3} title="Test it" body="Check the keys are accepted, then send yourself a small prompt to see the whole payment work.">
        {err && <Alert>{err}</Alert>}
        <div className="flex flex-wrap items-center gap-3">
          <Button type="button" variant="secondary" loading={testing} disabled={!cfg.ready || !canEdit} onClick={testConnection}>
            <RefreshCw size={15} /> Test connection
          </Button>
          {cfg.last_test_at && (
            <span className={cx("inline-flex items-center gap-1.5 text-sm", cfg.last_test_ok ? "text-led-green" : "text-danger-ink")}>
              {cfg.last_test_ok ? <CheckCircle2 size={15} /> : <XCircle size={15} />}
              {cfg.last_test_message} <span className="text-muted">({timeAgo(cfg.last_test_at)})</span>
            </span>
          )}
        </div>
        {!cfg.callback_ready && (
          <Alert tone="amber">
            This server has no public HTTPS address yet, so the gateway can&rsquo;t send payment confirmations here. Test prompts still reach the phone; Syltech confirms them by asking the gateway a minute later. Live payments need the staging or production server.
          </Alert>
        )}
        <form onSubmit={sendPrompt} className="flex flex-wrap items-end gap-3" noValidate>
          <TextField label="Your Safaricom number" type="tel" autoComplete="tel" placeholder="0712 345 678" className="w-56" disabled={!cfg.ready || !canEdit}
            value={phone} onChange={(e) => setPhone(e.target.value)} />
          <Button type="submit" loading={sending} disabled={!cfg.ready || !canEdit || phone.replace(/\D/g, "").length < 9}>
            <PhoneCall size={15} /> Send KES {mode?.mode === "dev" ? mode.charge : 1} prompt
          </Button>
        </form>
        {tx && <PromptProgress tx={tx} />}
      </Step>
    </section>
  );
}

function PromptProgress({ tx }: { tx: Tx }) {
  const stages = [
    { key: "queued", label: "Sending to Safaricom" },
    { key: "prompted", label: "PIN prompt on the phone" },
    { key: "done", label: tx.status === "failed" ? "Not completed" : "Paid" },
  ];
  const at = tx.status === "queued" ? 0 : tx.status === "prompted" ? 1 : 2;
  return (
    <div className="rounded-md border border-line bg-black/40 px-4 py-4" aria-live="polite">
      <ol className="flex flex-col gap-2.5 sm:flex-row sm:gap-6">
        {stages.map((s, i) => {
          const done = i < at || (i === 2 && tx.status === "paid");
          const failed = i === 2 && tx.status === "failed";
          const active = i === at && !done && !failed;
          return (
            <li key={s.key} className={cx("inline-flex items-center gap-2 text-sm", done ? "text-ink" : failed ? "text-danger-ink" : active ? "text-ink" : "text-muted")}>
              {done ? <CheckCircle2 size={16} className="text-led-green" /> : failed ? <XCircle size={16} /> : active ? (
                <span className="size-4 animate-spin rounded-full border-2 border-led-amber border-r-transparent" />
              ) : <span className="size-4 rounded-full border border-line-strong" />}
              {s.label}
            </li>
          );
        })}
      </ol>
      {tx.status === "paid" && <p className="mt-3 text-sm text-led-green">Received KES {Number(tx.charged_amount ?? tx.amount)} · receipt <span className="font-mono">{tx.receipt}</span></p>}
      {tx.status === "failed" && <p className="mt-3 text-sm text-danger-ink">{tx.failure_reason}</p>}
    </div>
  );
}

/** Customers can also pay from the M-Pesa menu (Paybill → account number) without a prompt (Daraja C2B). */
function Paybill({ cfg, canEdit, onDone }: { cfg: Config; canEdit: boolean; onDone: (c: Config) => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState(cfg.c2b_error ?? "");
  const on = Boolean(cfg.c2b_registered_at);
  const number = cfg.fields.kind === "till" ? cfg.fields.till_number : cfg.fields.shortcode;
  async function enable() {
    setBusy(true); setErr("");
    try { onDone(await api<Config>("/isp/payments/c2b", { method: "POST" })); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); } finally { setBusy(false); }
  }
  return (
    <section data-tour="paybill" className="panel flex flex-col gap-3 px-6 py-5">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="max-w-xl">
          <h3 className="font-medium text-ink">Paybill payments from the M-Pesa menu</h3>
          <p className="mt-1 text-sm text-ink-2">
            Home customers can pay any time without a prompt: <span className="text-ink">Lipa na M-Pesa → {cfg.fields.kind === "till" ? "Buy Goods" : "Paybill"} → {number}</span>
            {cfg.fields.kind !== "till" && <>, account <span className="text-ink">their PPPoE username</span> (or the phone number on their account)</>}.
            The money goes to their credit and renews their package when it covers it. Payments that match nobody wait under Payments for you to assign.
          </p>
        </div>
        {on ? <span className="label-mono text-led-green">on</span> : <span className="label-mono text-muted">off</span>}
      </div>
      {err && <Alert>{err}</Alert>}
      {on ? (
        <p className="text-xs text-muted">Registered with Safaricom {timeAgo(cfg.c2b_registered_at!)}. Changed your keys or number? Register again.</p>
      ) : !cfg.callback_ready ? (
        <Alert tone="amber">Syltech needs a public https address before Safaricom can send paybill payments (set when Syltech goes live).</Alert>
      ) : null}
      {canEdit && (
        <div><Button variant={on ? "secondary" : "primary"} loading={busy} onClick={enable}>{on ? "Register again" : "Accept paybill payments"}</Button></div>
      )}
    </section>
  );
}
