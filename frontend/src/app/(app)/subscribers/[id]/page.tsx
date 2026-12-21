"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useEffect, useState } from "react";
import { ArrowLeft, Check, Copy, Eye, KeyRound, Power, RefreshCw, Smartphone, Ticket } from "lucide-react";

import { SubscriberLive } from "@/components/customer-health";
import { CustomerLocation } from "@/components/customer-location";
import { Alert, Button, cx, Led, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError, money } from "@/lib/api";
import { type PackageList, validity } from "@/lib/packages";
import { forget, type RouterPage, usePoll } from "@/lib/routers";
import { useSession } from "@/lib/session";
import { displayName, fmtDate, login, phoneLocal, relative, SOURCE_LABEL, STATE_LABEL, STATE_LED, type SubscriberDetail } from "@/lib/subscribers";
import { usePathParam } from "@/lib/route-param";

export default function SubscriberPage() {
  const id = usePathParam("/subscribers/");
  return <Suspense fallback={<Spinner label="Loading" />}><Detail id={id} /></Suspense>;
}

function Detail({ id }: { id: string }) {
  const { isp } = useSession();
  const isNew = useSearchParams().get("new") === "1";
  const { data: s, error, setData } = usePoll(() => api<SubscriberDetail>(`/subscribers/${id}`), 15000, [id], `sub:${id}`);
  const canEdit = ["owner", "admin", "support"].includes(isp?.role ?? "");
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!s) return <Spinner label="Loading subscriber" />;
  const changed = (d: SubscriberDetail) => { forget("subs:"); setData(d); };

  return (
    <div className="max-w-5xl">
      <Link href="/subscribers" className="mb-6 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink"><ArrowLeft size={15} /> Subscribers</Link>
      <header className="mb-6 flex flex-wrap items-end justify-between gap-4">
        <div>
          <h1 className="text-2xl font-semibold text-ink">{displayName(s)}</h1>
          <p className="mt-1 font-mono text-sm text-muted">{s.kind === "pppoe" ? "PPPoE" : "Hotspot"} · {login(s)}</p>
        </div>
        <Led color={STATE_LED[s.state]}>{STATE_LABEL[s.state]}</Led>
      </header>

      {isNew && s.kind === "pppoe" && <Alert tone="teal">Subscriber added. Share the username and password below with them.</Alert>}
      {isNew && s.kind === "hotspot" && (
        <Alert tone="teal">Subscriber added. Tell them to sign in on your Wi-Fi with <span className="font-mono">{s.username}</span> (it&rsquo;s their password too). That first sign-in links their phone.</Alert>
      )}

      <div className="mt-4 grid gap-4 lg:grid-cols-[minmax(0,1fr)_340px]">
        <div className="flex flex-col gap-4">
          <Service s={s} canEdit={canEdit} onChange={changed} />
          <CustomerLocation s={s} onChange={changed} canLocate={["owner", "admin", "support", "technician"].includes(isp?.role ?? "")} />
          <History s={s} />
        </div>
        <div className="flex flex-col gap-4">
          <SubscriberLive id={s.id} />
          <Services s={s} canEdit={canEdit} onChange={changed} />
          {s.kind === "pppoe" ? <Credentials s={s} canEdit={canEdit} autoShow={isNew} /> : s.username && <HotspotLogin s={s} canEdit={canEdit} onChange={changed} />}
          <Details s={s} canEdit={canEdit} onChange={changed} />
          <RouterStatus s={s} />
          {canEdit && <Danger s={s} onChange={changed} canDelete={["owner", "admin"].includes(isp?.role ?? "")} />}
        </div>
      </div>
    </div>
  );
}

function Service({ s, canEdit, onChange }: { s: SubscriberDetail; canEdit: boolean; onChange: (d: SubscriberDetail) => void }) {
  const { isp } = useSession();
  const canSetExpiry = ["owner", "admin"].includes(isp?.role ?? "");  // it can give free time
  const { data: packages } = usePoll(() => api<PackageList>("/packages"), 120000, [], "packages");
  const options = (packages?.items ?? []).filter((p) => p.kind === s.kind && p.is_active);
  const [pkg, setPkg] = useState(s.package?.id ?? "");
  const [price, setPrice] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const chosen = options.find((p) => p.id === pkg);
  const live = s.expires_at && new Date(s.expires_at) > new Date();
  const renewing = live && chosen && s.package?.id === chosen.id;

  // How much of the paid time is used up: from the start of the period running now (the earliest one not yet over)
  // to the final end, so a renewal queued after it extends the bar instead of emptying it.
  const now = Date.now();
  const running = s.history.filter((h) => new Date(h.expires_at).getTime() > now);
  const from = running.length ? Math.min(...running.map((h) => new Date(h.starts_at).getTime())) : 0;
  const to = s.expires_at ? new Date(s.expires_at).getTime() : 0;
  const pct = live && from && to > from ? Math.min(100, Math.max(0, ((now - from) / (to - from)) * 100)) : 100;

  async function assign() {
    setBusy(true);
    setErr("");
    try {
      onChange(await api<SubscriberDetail>(`/subscribers/${s.id}/package`, { method: "POST", body: { package_id: pkg, price: price || null } }));
      setPrice("");
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="panel px-6 py-5">
      <div className="flex flex-wrap items-baseline justify-between gap-2">
        <h2 className="label-mono">Service</h2>
        {Number(s.credit) > 0 && <span className="text-sm text-ink-2">Credit <span className="font-mono text-ink">{money(s.credit)}</span>{s.package ? ` · renews when it reaches ${money(s.package.price)}` : ""}</span>}
      </div>
      {s.paybill && (
        <p className="mt-2 text-xs text-muted">
          Pays from the M-Pesa menu: {s.paybill.kind === "till" ? "Buy Goods" : "Paybill"} <span className="font-mono text-ink-2">{s.paybill.number}</span>
          {s.paybill.kind !== "till" && <>, account <span className="font-mono text-ink-2">{s.paybill.account}</span></>}
        </p>
      )}
      {s.package ? (
        <div className="mt-3">
          <div className="flex flex-wrap items-baseline justify-between gap-2">
            <span className="text-xl font-medium text-ink">{s.package.name}</span>
            <span className={cx("text-sm", s.state === "expired" ? "text-danger-ink" : s.state === "expiring" ? "text-led-amber" : "text-ink-2")}>
              {live ? `Ends ${relative(s.expires_at)}` : `Ended ${relative(s.expires_at)}`} · {fmtDate(s.expires_at)}
            </span>
          </div>
          <div className="mt-3 h-1.5 overflow-hidden rounded-full bg-line-strong" aria-hidden>
            <div className={cx("h-full rounded-full", s.state === "expiring" ? "bg-led-amber" : live ? "bg-teal" : "bg-led-red/70")} style={{ width: `${pct}%` }} />
          </div>
          {canSetExpiry && <ExpiryEditor s={s} onChange={onChange} />}
        </div>
      ) : (
        <p className="mt-2 text-ink-2">No package yet. Give them one below, or they can pay by M-Pesa.</p>
      )}
      {canEdit && (
        <div className="mt-5 flex flex-col gap-3 border-t border-line pt-4">
          {err && <Alert>{err}</Alert>}
          <div className="flex flex-wrap items-end gap-3">
            <SelectField label={s.package ? "Renew or change package" : "Give a package"} className="min-w-64 flex-1" value={pkg} onChange={(e) => setPkg(e.target.value)}>
              <option value="" disabled>Choose a package</option>
              {options.map((p) => <option key={p.id} value={p.id}>{p.name} · {money(p.price)} · {validity(p)}</option>)}
            </SelectField>
            <TextField label="Amount received (KES)" inputMode="decimal" className="w-44" placeholder={chosen ? String(Number(chosen.price)) : ""} value={price} onChange={(e) => setPrice(e.target.value)} />
            <Button loading={busy} disabled={!pkg} onClick={assign}>{renewing ? "Renew" : "Start package"}</Button>
          </div>
          <p className="text-sm text-muted">
            {renewing ? `Adds ${chosen ? validity(chosen) : ""} after the current period ends, so no days are lost.` : "Starts now."} Recorded as added by staff (e.g. paid in cash).
          </p>
          <PayOrVoucher s={s} packageId={pkg} onDone={onChange} />
        </div>
      )}
    </section>
  );
}

type Tx = { id: string; status: "queued" | "prompted" | "paid" | "failed"; failure_reason: string; amount: string };

/** Other ways to give a package: an M-Pesa prompt to the customer's phone, or a voucher code. */
/** "Change when it ends": an exact date and time, or a quick +1 day / +1 week / end now, with an optional reason.
 * Owner and admins only (it can give free time). Ending it now disconnects them; extending reconnects them. */
function ExpiryEditor({ s, onChange }: { s: SubscriberDetail; onChange: (d: SubscriberDetail) => void }) {
  const [open, setOpen] = useState(false);
  const [when, setWhen] = useState("");
  const [reason, setReason] = useState("");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  // datetime-local wants local time without a zone: "2026-11-18T14:30"
  const local = (d: Date) => new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
  const base = () => { const cur = s.expires_at ? new Date(s.expires_at) : new Date(); return cur > new Date() ? cur : new Date(); };
  function begin() { setWhen(local(s.expires_at ? new Date(s.expires_at) : new Date())); setReason(""); setErr(""); setOpen(true); }
  const chosen = when ? new Date(when) : null;
  const endsNow = chosen ? chosen <= new Date() : false;

  async function save() {
    if (!chosen) return;
    setBusy(true); setErr("");
    try {
      onChange(await api<SubscriberDetail>(`/subscribers/${s.id}/expiry`, { method: "PUT", body: { expires_at: chosen.toISOString(), reason: reason.trim() } }));
      setOpen(false);
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(false); }
  }

  if (!open) return (
    <button type="button" onClick={begin} className="mt-2 text-sm text-ink-2 underline underline-offset-2 hover:text-ink" data-tour="sub-expiry">
      Change when it ends
    </button>
  );
  return (
    <div className="mt-3 flex flex-col gap-3 rounded-lg border border-line-strong p-4" data-tour="sub-expiry">
      <div className="flex flex-wrap items-end gap-2">
        <label className="flex flex-col gap-1.5 text-sm font-medium text-ink">Service ends
          <input type="datetime-local" value={when} onChange={(e) => setWhen(e.target.value)}
            className="h-10 rounded-lg border border-line-strong bg-page px-3 text-sm text-ink focus:border-teal focus:outline-none" />
        </label>
        {([["+1 day", 1], ["+1 week", 7], ["+30 days", 30]] as const).map(([label, days]) => (
          <button key={label} type="button" onClick={() => setWhen(local(new Date(base().getTime() + days * 86400000)))}
            className="h-10 rounded-lg border border-line-strong px-3 text-sm text-ink-2 hover:text-ink">{label}</button>
        ))}
        <button type="button" onClick={() => setWhen(local(new Date()))} className="h-10 rounded-lg border border-line-strong px-3 text-sm text-danger-ink hover:border-led-red">End now</button>
      </div>
      <TextField label="Reason (optional, kept in the activity log)" value={reason} maxLength={200} onChange={(e) => setReason(e.target.value)} placeholder="e.g. Goodwill: outage last week" />
      {chosen && (
        <p className={cx("text-sm", endsNow ? "text-danger-ink" : "text-ink-2")}>
          {endsNow ? "Their service ends now and they're disconnected." : `Their service runs until ${fmtDate(chosen.toISOString())} (${relative(chosen.toISOString())}). If it had ended, they're reconnected.`}
        </p>
      )}
      {err && <Alert>{err}</Alert>}
      <div className="flex gap-2">
        <Button loading={busy} disabled={!chosen} variant={endsNow ? "danger" : "primary"} onClick={save}>{endsNow ? "End service now" : "Save"}</Button>
        <Button variant="ghost" onClick={() => setOpen(false)} disabled={busy}>Cancel</Button>
      </div>
    </div>
  );
}

function PayOrVoucher({ s, packageId, onDone }: { s: SubscriberDetail; packageId: string; onDone: (d: SubscriberDetail) => void }) {
  const { isp } = useSession();
  const [mode, setMode] = useState<"" | "pay" | "voucher">("");
  const [phone, setPhone] = useState(s.phone ? phoneLocal(s.phone) : "");
  const [code, setCode] = useState("");
  const [tx, setTx] = useState<Tx | null>(null);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);

  function follow(id: string, n = 0) {
    setTimeout(async () => {
      try {
        const t = await api<Tx>(`/isp/payments/transactions/${id}`);
        setTx(t);
        if (t.status === "paid") {
          setTimeout(async () => onDone(await api<SubscriberDetail>(`/subscribers/${s.id}`)), 1200);
          return;
        }
        if (t.status === "failed") return;
      } catch { /* keep trying */ }
      if (n < 60) follow(id, n + 1);
    }, n < 20 ? 2000 : 4000);
  }

  async function sendPrompt() {
    setBusy(true);
    setErr("");
    try {
      const t = await api<Tx>(`/subscribers/${s.id}/pay`, { method: "POST", body: { package_id: packageId, phone } });
      setTx(t);
      follow(t.id);
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(false);
    }
  }

  async function redeem() {
    setBusy(true);
    setErr("");
    try {
      await api("/vouchers/redeem", { method: "POST", body: { code, subscriber_id: s.id } });
      onDone(await api<SubscriberDetail>(`/subscribers/${s.id}`));
      setCode("");
      setMode("");
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex flex-col gap-3 border-t border-line pt-4">
      <div className="flex flex-wrap gap-2">
        <Button variant={mode === "pay" ? "primary" : "secondary"} className="h-9" onClick={() => setMode(mode === "pay" ? "" : "pay")} disabled={!packageId}>
          <Smartphone size={15} /> Send M-Pesa prompt
        </Button>
        {isp?.addons.vouchers && (
          <Button variant={mode === "voucher" ? "primary" : "secondary"} className="h-9" onClick={() => setMode(mode === "voucher" ? "" : "voucher")}>
            <Ticket size={15} /> Use a voucher
          </Button>
        )}
      </div>
      {err && <Alert>{err}</Alert>}
      {mode === "pay" && (tx ? (
        <p className="text-sm" aria-live="polite">
          {tx.status === "paid" ? <span className="text-led-green">Paid. The package is on.</span>
            : tx.status === "failed" ? <span className="text-danger-ink">{tx.failure_reason || "Payment failed."} <button className="underline" onClick={() => setTx(null)}>Try again</button></span>
            : <span className="text-ink-2">{tx.status === "prompted" ? "Waiting for the customer to enter their PIN…" : "Sending the prompt…"}</span>}
        </p>
      ) : (
        <div className="flex flex-wrap items-end gap-3">
          <TextField label="Customer's M-Pesa number" type="tel" className="w-60" value={phone} onChange={(e) => setPhone(e.target.value)} />
          <Button loading={busy} disabled={!packageId || phone.replace(/\D/g, "").length < 9} onClick={sendPrompt}>Send prompt</Button>
        </div>
      ))}
      {mode === "voucher" && (
        <div className="flex flex-wrap items-end gap-3">
          <TextField label="Voucher code" className="w-48" spellCheck={false} value={code} onChange={(e) => setCode(e.target.value.toUpperCase())} placeholder="ABCD-EFGH" />
          <Button loading={busy} disabled={code.replace(/[^A-Z0-9]/g, "").length < 6} onClick={redeem}>Use code</Button>
        </div>
      )}
    </div>
  );
}

function History({ s }: { s: SubscriberDetail }) {
  return (
    <section className="panel overflow-x-auto">
      <h2 className="label-mono px-5 pt-4">History</h2>
      {s.history.length === 0 ? <p className="px-5 py-5 text-sm text-muted">Nothing yet.</p> : (
        <table className="mt-2 w-full min-w-[520px] text-left text-sm">
          <thead className="text-muted"><tr className="border-b border-line">
            <th scope="col" className="px-5 py-2.5 font-medium">Package</th>
            <th scope="col" className="px-5 py-2.5 font-medium">Paid</th>
            <th scope="col" className="px-5 py-2.5 font-medium">Period</th>
            <th scope="col" className="px-5 py-2.5 font-medium">How</th>
          </tr></thead>
          <tbody className="divide-y divide-line">
            {s.history.map((h, i) => (
              <tr key={i}>
                <td className="px-5 py-3 text-ink">{h.package_name}</td>
                <td className="px-5 py-3 font-mono text-ink-2">{money(h.price)}</td>
                <td className="px-5 py-3 text-ink-2">{fmtDate(h.starts_at)} → {fmtDate(h.expires_at)}</td>
                <td className="px-5 py-3 text-ink-2">{SOURCE_LABEL[h.source] ?? h.source}{h.created_by ? ` · ${h.created_by}` : ""}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  );
}

function Credentials({ s, canEdit, autoShow }: { s: SubscriberDetail; canEdit: boolean; autoShow: boolean }) {
  const [pw, setPw] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState("");
  const [shownOnce, setShownOnce] = useState(false);

  async function load(reset = false) {
    setBusy(true);
    try {
      const r = await api<{ username: string; password: string }>(`/subscribers/${s.id}/password${reset ? "?reset=true" : ""}`, { method: "POST" });
      setPw(r.password);
    } finally {
      setBusy(false);
    }
  }
  useEffect(() => {
    if (autoShow && !shownOnce && canEdit) {
      setShownOnce(true);
      void load();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoShow, canEdit]);
  const copy = async (k: string, v: string) => { try { await navigator.clipboard.writeText(v); setCopied(k); setTimeout(() => setCopied(""), 1500); } catch { /* blocked */ } };

  return (
    <section className="panel px-5 py-4">
      <h2 className="label-mono flex items-center gap-2"><KeyRound size={13} /> PPPoE login</h2>
      <dl className="mt-3 flex flex-col gap-2 text-sm">
        <div className="flex items-center justify-between gap-2">
          <dt className="text-muted">Username</dt>
          <dd className="flex items-center gap-1 font-mono text-ink">{s.username}
            <button onClick={() => copy("u", s.username)} className="p-1 text-muted hover:text-ink" aria-label="Copy username">{copied === "u" ? <Check size={13} /> : <Copy size={13} />}</button>
          </dd>
        </div>
        <div className="flex items-center justify-between gap-2">
          <dt className="text-muted">Password</dt>
          <dd className="flex items-center gap-1 font-mono text-ink">
            {pw ?? "••••••••"}
            {pw ? (
              <button onClick={() => copy("p", pw)} className="p-1 text-muted hover:text-ink" aria-label="Copy password">{copied === "p" ? <Check size={13} /> : <Copy size={13} />}</button>
            ) : canEdit && (
              <button onClick={() => load()} disabled={busy} className="p-1 text-muted hover:text-ink" aria-label="Show password"><Eye size={14} /></button>
            )}
          </dd>
        </div>
      </dl>
      {canEdit && (
        <button onClick={() => load(true)} disabled={busy} className="mt-3 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink">
          <RefreshCw size={13} /> Reset password
        </button>
      )}
      <p className="mt-2 text-xs text-muted">Viewing or resetting is recorded in the audit log.</p>
    </section>
  );
}

/** A hotspot customer's login code: username and password on the router, so they can sign in on any device from
 * the portal's Login tab. Staff read it out over the phone, or give a new one if it got shared. */
function HotspotLogin({ s, canEdit, onChange }: { s: SubscriberDetail; canEdit: boolean; onChange: (d: SubscriberDetail) => void }) {
  const [copied, setCopied] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function renew() {
    setBusy(true);
    setErr("");
    try {
      onChange(await api<SubscriberDetail>(`/subscribers/${s.id}/new-code`, { method: "POST" }));
      setConfirming(false);
    } catch (e) {
      setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech.");
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="panel px-5 py-4" data-tour="sub-login-code">
      <h2 className="label-mono flex items-center gap-2"><KeyRound size={13} /> Hotspot login</h2>
      <div className="mt-3 flex items-center justify-between gap-2">
        <span className="font-mono text-2xl font-medium tracking-[0.2em] text-ink">{s.username}</span>
        <button onClick={async () => { try { await navigator.clipboard.writeText(s.username); setCopied(true); setTimeout(() => setCopied(false), 1500); } catch { /* blocked */ } }}
          className="p-1.5 text-muted hover:text-ink" aria-label="Copy login code">{copied ? <Check size={15} /> : <Copy size={15} />}</button>
      </div>
      <p className="mt-1 text-xs text-muted">Username and password are both this. They type it under Login on the Wi-Fi page, or to sign in to their customer account (Sign in → Internet customer on the Syltech website).</p>
      {canEdit && (confirming ? (
        <div className="mt-3 rounded-lg border border-line-strong p-3 text-sm">
          <p className="text-ink-2">Phones signed in with {s.username} drop off and need the new code.</p>
          {err && <p className="mt-2 text-danger-ink">{err}</p>}
          <div className="mt-2 flex gap-2">
            <Button onClick={renew} loading={busy} className="h-9 px-3">Give a new code</Button>
            <Button variant="ghost" onClick={() => setConfirming(false)} className="h-9 px-3">Keep this one</Button>
          </div>
        </div>
      ) : (
        <button onClick={() => setConfirming(true)} className="mt-3 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink">
          <RefreshCw size={13} /> New code
        </button>
      ))}
    </section>
  );
}

function Details({ s, canEdit, onChange }: { s: SubscriberDetail; canEdit: boolean; onChange: (d: SubscriberDetail) => void }) {
  const [editing, setEditing] = useState(false);
  const [name, setName] = useState(s.full_name);
  const [username, setUsername] = useState(s.username);
  const [routerId, setRouterId] = useState(s.router?.id ?? "");
  const { data: routers } = usePoll(() => api<RouterPage>("/routers?page_size=100"), 120000, [], "routers");
  const eligible = (routers?.items ?? []).filter((x) => x.mode === "both" || x.mode === s.kind || x.id === s.router?.id);
  const [phone, setPhone] = useState(s.phone ? phoneLocal(s.phone) : "");
  const [location, setLocation] = useState(s.location);
  const [mac, setMac] = useState(s.mac_address);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);

  async function save() {
    setBusy(true);
    setErrors({});
    try {
      onChange(await api<SubscriberDetail>(`/subscribers/${s.id}`, { method: "PATCH", body: { full_name: name, phone, location, mac_address: mac, ...(username !== s.username ? { username } : {}),
        ...(s.kind === "hotspot" && routerId !== (s.router?.id ?? "") ? { router_id: routerId || null } : {}) } }));
      setEditing(false);
    } catch (e) {
      if (e instanceof ApiError) setErrors({ ...e.fieldErrors(), form: e.message });
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className="panel px-5 py-4">
      <div className="flex items-center justify-between">
        <h2 className="label-mono">Details</h2>
        {canEdit && !editing && <button onClick={() => setEditing(true)} className="text-sm text-ink-2 hover:text-ink">Edit</button>}
      </div>
      {editing ? (
        <div className="mt-3 flex flex-col gap-3">
          <TextField label="Name (username)" value={username} spellCheck={false} autoCapitalize="none" onChange={(e) => setUsername(e.target.value.replace(/\s+/g, "."))} error={errors.username}
            hint={username !== s.username ? "Their router login changes too: tell them the new one." : undefined} />
          {s.kind === "hotspot" && <SelectField label="Router" value={routerId} onChange={(e) => setRouterId(e.target.value)} error={errors.router_id}
            hint={routerId !== (s.router?.id ?? "") ? "Syltech moves their login to the new router and removes it from the old one." : undefined}>
            <option value="">All my hotspot routers</option>
            {eligible.map((x) => <option key={x.id} value={x.id}>{x.name}{x.site ? ` · ${x.site}` : ""}</option>)}
          </SelectField>}
          <TextField label="Full name" value={name} onChange={(e) => setName(e.target.value)} error={errors.full_name} />
          <TextField label="Phone" type="tel" value={phone} onChange={(e) => setPhone(e.target.value)} error={errors.phone} />
          {s.kind === "pppoe" && <TextField label="Location" value={location} onChange={(e) => setLocation(e.target.value)} error={errors.location} />}
          <TextField label={s.kind === "pppoe" ? "Lock to device (MAC)" : "Device MAC"} value={mac} onChange={(e) => setMac(e.target.value)} error={errors.mac_address}
            hint={s.kind === "hotspot" ? "Empty: their next sign-in on the Wi-Fi fills it in." : undefined} />
          <div className="flex gap-2"><Button loading={busy} onClick={save}>Save</Button><Button variant="ghost" onClick={() => setEditing(false)}>Cancel</Button></div>
        </div>
      ) : (
        <dl className="mt-3 flex flex-col gap-2 text-sm">
          {[["Phone", s.phone ? phoneLocal(s.phone) : "–"], ["Location", s.location || "–"],
            [s.kind === "pppoe" ? "Locked to" : "Device", s.mac_address || (s.kind === "pppoe" ? "Any device" : "Linked at first sign-in")], ["Added", fmtDate(s.created_at)]].map(([k, v]) => (
            <div key={k} className="flex justify-between gap-3"><dt className="text-muted">{k}</dt><dd className="truncate text-right text-ink">{v}</dd></div>
          ))}
        </dl>
      )}
    </section>
  );
}

function RouterStatus({ s }: { s: SubscriberDetail }) {
  const where = s.kind === "pppoe"
    ? (s.router ? `Last seen on ${s.router.name}` : "All PPPoE routers · not seen online yet")
    : s.router?.name ?? "All hotspot routers";
  const { led, text } = s.sync_state === "synced" ? { led: "green" as const, text: "On the router" }
    : s.sync_state === "error" ? { led: "red" as const, text: s.sync_error || "Router problem" }
    : s.sync_state === "pending" ? { led: "amber" as const, text: "Updating the router…" } : { led: "off" as const, text: "–" };
  return (
    <section className="panel px-5 py-4">
      <h2 className="label-mono">Router</h2>
      <p className="mt-2 text-sm text-ink">{s.router ? <Link href={`/routers/${s.router.id}`} className="hover:text-teal">{where}</Link> : where}</p>
      <div className="mt-1"><Led color={led} blink={led === "amber"}>{text}</Led></div>
    </section>
  );
}

function Danger({ s, onChange, canDelete }: { s: SubscriberDetail; onChange: (d: SubscriberDetail) => void; canDelete: boolean }) {
  const nav = useRouter();
  const [busy, setBusy] = useState(false);
  const [confirm, setConfirm] = useState(false);
  async function toggle() {
    setBusy(true);
    try { onChange(await api<SubscriberDetail>(`/subscribers/${s.id}/disabled`, { method: "POST", body: { disabled: !s.is_disabled } })); }
    finally { setBusy(false); }
  }
  async function remove() {
    setBusy(true);
    await api(`/subscribers/${s.id}`, { method: "DELETE" });
    forget("subs:");
    nav.replace("/subscribers");
  }
  return (
    <section className="panel flex flex-col gap-3 px-5 py-4">
      <Button variant="secondary" loading={busy} onClick={toggle}><Power size={15} /> {s.is_disabled ? "Switch back on" : "Switch off"}</Button>
      <p className="text-xs text-muted">{s.is_disabled ? "They can't connect until switched back on." : "Cuts them off now without losing their remaining time."}</p>
      {canDelete && (confirm ? (
        <span className="flex items-center gap-2 text-sm"><Button variant="danger" loading={busy} onClick={remove}>Delete for good</Button><Button variant="ghost" onClick={() => setConfirm(false)}>Keep</Button></span>
      ) : (
        <button onClick={() => setConfirm(true)} className="self-start text-sm text-danger-ink hover:text-led-red">Delete subscriber</button>
      ))}
    </section>
  );
}

/** One customer, several services (home + shop, PPPoE + a hotspot phone): each with its own package. */
function Services({ s, canEdit, onChange }: { s: SubscriberDetail; canEdit: boolean; onChange: (d: SubscriberDetail) => void }) {
  const [busy, setBusy] = useState(false);
  const owner = s.account?.name || s.full_name || "this customer";
  return (
    <section className="panel px-5 py-4" aria-label="Services">
      <div className="flex items-baseline justify-between gap-2">
        <h2 className="font-medium">{s.siblings.length ? `${owner.split(" ")[0]}’s services` : "Services"}</h2>
        {s.siblings.length > 0 && <span className="text-xs text-muted">{s.siblings.length + 1} in all</span>}
      </div>
      {s.siblings.length > 0 ? (
        <ul className="mt-2 divide-y divide-line">
          {s.siblings.map((o) => (
            <li key={o.id} className="flex items-center justify-between gap-3 py-2 text-sm">
              <Link href={`/subscribers/${o.id}`} className="min-w-0 hover:underline">
                <span className="block truncate text-ink">{o.kind === "pppoe" ? o.login : `Hotspot · ${o.login}`}</span>
                <span className="block truncate text-xs text-muted">{o.package || "No package"}</span>
              </Link>
              <Led color={STATE_LED[o.state]}>{STATE_LABEL[o.state]}</Led>
            </li>
          ))}
        </ul>
      ) : (
        <p className="mt-1 text-sm text-ink-2">A second line (a shop, another house) or a phone on your hotspot can belong to the same customer, each with its own package.</p>
      )}
      {canEdit && (
        <div className="mt-3 flex flex-wrap gap-x-4 gap-y-1">
          <Link href={`/subscribers/new?for=${s.id}`} className="text-sm text-ink underline underline-offset-4">+ Add another service for {owner.split(" ")[0]}</Link>
          {s.account && (
            <button disabled={busy} className="text-sm text-ink-2 underline underline-offset-4 hover:text-ink disabled:opacity-50"
              onClick={async () => { setBusy(true); try { onChange(await api<SubscriberDetail>(`/subscribers/${s.id}/separate`, { method: "POST" })); } finally { setBusy(false); } }}>
              Separate this one
            </button>
          )}
        </div>
      )}
    </section>
  );
}
