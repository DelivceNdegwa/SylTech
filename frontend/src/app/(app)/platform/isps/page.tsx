"use client";

import Link from "next/link";
import { redirect } from "next/navigation";
import { Fragment, useCallback, useEffect, useState, type FormEvent } from "react";
import { ArrowRight, Building2, Check, ChevronDown, Copy, Plus, Search } from "lucide-react";

import { DurationField } from "@/components/duration-field";
import { Alert, Button, cx, EmptyState, Led, PageHeader, Spinner, TextField } from "@/components/ui";
import { api, ApiError, type ISPRow, type Page, type Tier } from "@/lib/api";
import { useSession } from "@/lib/session";
import { remainingText, type SetupProgress } from "@/lib/setup";

const STATUS_LED = { active: "green", expired: "amber", suspended: "red" } as const;
const STATUS_TEXT = { active: "Active", expired: "Plan expired", suspended: "Suspended" } as const;
const when = (iso: string) => new Date(iso).toLocaleString("en-KE", { timeZone: "Africa/Nairobi", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

function left(iso: string) {
  const ms = new Date(iso).getTime() - Date.now();
  if (ms <= 0) return "ended";
  const m = Math.round(ms / 60000);
  return m < 60 ? `${m} min left` : m < 2880 ? `${Math.round(m / 60)} h left` : `${Math.round(m / 1440)} days left`;
}

function PaymentState({ isp }: { isp: ISPRow }) {
  if (isp.paid_at) return <span>Paid</span>;
  if (!isp.trial_ends_at) return <span className="text-muted">No trial</span>;
  return isp.trial_over
    ? <span className="text-warn-ink">Trial ended {when(isp.trial_ends_at)}</span>
    : <span>Free trial · {left(isp.trial_ends_at)}</span>;
}

export default function PlatformISPsPage() {
  const { user } = useSession();
  if (!user.is_platform_admin) redirect("/overview");
  return <PlatformISPsPageInner />;
}

function PlatformISPsPageInner() {
  const [q, setQ] = useState("");
  const [status, setStatus] = useState("");
  const [page, setPage] = useState(1);
  const [data, setData] = useState<Page<ISPRow> | null>(null);
  const [tiers, setTiers] = useState<Tier[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState<string | null>(null);
  const [adding, setAdding] = useState(false);
  const [openRow, setOpenRow] = useState<string | null>(null);

  const load = useCallback(async () => {
    const params = new URLSearchParams({ page: String(page), page_size: "25" });
    if (q.trim()) params.set("q", q.trim());
    if (status) params.set("status", status);
    try {
      setData(await api<Page<ISPRow>>(`/platform/isps?${params}`));
      setError("");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Couldn't load ISPs.");
    }
  }, [q, status, page]);

  useEffect(() => {
    const t = setTimeout(load, 250); // debounce typing
    return () => clearTimeout(t);
  }, [load]);

  useEffect(() => {
    api<Tier[]>("/platform/tiers").then(setTiers).catch(() => {});
  }, []);

  async function update(id: string, body: Record<string, unknown>) {
    setBusy(id);
    try {
      const row = await api<ISPRow>(`/platform/isps/${id}`, { method: "PATCH", body });
      setData((d) => d && { ...d, items: d.items.map((i) => (i.id === id ? row : i)) });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Couldn't save the change.");
    } finally {
      setBusy(null);
    }
  }

  const pages = data ? Math.max(1, Math.ceil(data.total / data.page_size)) : 1;

  return (
    <>
      <PageHeader title="ISPs" description="Every business using Syltech. Add one, follow its setup, change a plan, mark it paid or suspend access."
        actions={<Button data-tour="add-isp" onClick={() => setAdding((v) => !v)}><Plus size={16} /> Add ISP</Button>} />
      {adding && <AddISP tiers={tiers} onClose={() => setAdding(false)} onAdded={() => load()} />}

      <div className="mb-5 flex flex-wrap gap-3">
        <label className="relative min-w-64 flex-1">
          <span className="sr-only">Search ISPs</span>
          <Search size={16} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden />
          <input
            value={q}
            onChange={(e) => {
              setQ(e.target.value);
              setPage(1);
            }}
            placeholder="Search by name, email or phone"
            className="h-10 w-full rounded-lg border border-line-strong bg-surface pl-9 pr-3 focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/15"
          />
        </label>
        <label>
          <span className="sr-only">Filter by status</span>
          <select
            value={status}
            onChange={(e) => {
              setStatus(e.target.value);
              setPage(1);
            }}
            className="h-10 rounded-lg border border-line-strong bg-surface px-3 focus:border-teal focus:outline-none"
          >
            <option value="">All statuses</option>
            <option value="active">Active</option>
            <option value="expired">Plan expired</option>
            <option value="suspended">Suspended</option>
          </select>
        </label>
      </div>

      {error && (
        <div className="mb-4">
          <Alert>{error}</Alert>
        </div>
      )}

      {!data ? (
        <Spinner label="Loading ISPs" />
      ) : data.items.length === 0 ? (
        <EmptyState
          icon={<Building2 size={22} />}
          title={q || status ? "No ISPs match" : "No ISPs yet"}
          body={q || status ? "Try a different search or status." : "When an ISP signs up, it appears here."}
        />
      ) : (
        <div className="overflow-x-auto rounded-xl border border-line bg-surface">
          <table className="w-full min-w-[760px] text-left text-sm">
            <thead className="border-b border-line bg-surface-2 text-muted">
              <tr>
                <th scope="col" className="px-5 py-3 font-medium">ISP</th>
                <th scope="col" className="px-5 py-3 font-medium">Plan</th>
                <th scope="col" className="px-5 py-3 font-medium">Status</th>
                <th scope="col" className="px-5 py-3 font-medium">Payment</th>
                <th scope="col" className="px-5 py-3 font-medium">Joined</th>
                <th scope="col" className="px-5 py-3 font-medium"><span className="sr-only">Actions</span></th>
              </tr>
            </thead>
            <tbody className="divide-y divide-line">
              {data.items.map((isp) => (
                <Fragment key={isp.id}>
                <tr className="align-middle">
                  <td className="px-5 py-3.5">
                    <button onClick={() => setOpenRow(openRow === isp.id ? null : isp.id)} aria-expanded={openRow === isp.id}
                      className="group flex items-start gap-2 text-left">
                      <ChevronDown size={16} className={cx("mt-0.5 shrink-0 text-muted transition-transform", openRow === isp.id && "rotate-180")} />
                      <span>
                        <span className="block font-medium text-ink group-hover:underline">{isp.name}</span>
                        <span className="block text-muted">{isp.owner_email} &nbsp;{isp.phone}{isp.owner_joined === false && <span className="text-warn-ink"> · hasn&rsquo;t joined yet</span>}</span>
                      </span>
                    </button>
                  </td>
                  <td className="px-5 py-3.5">
                    <label className="sr-only" htmlFor={`tier-${isp.id}`}>Plan for {isp.name}</label>
                    <select
                      id={`tier-${isp.id}`}
                      value={tiers.find((t) => t.code === isp.tier_code)?.id ?? ""}
                      disabled={busy === isp.id || !tiers.length}
                      onChange={(e) => update(isp.id, { tier_id: Number(e.target.value) })}
                      className="h-9 rounded-md border border-line-strong bg-surface px-2"
                    >
                      {tiers.map((t) => (
                        <option key={t.id} value={t.id}>{t.name}</option>
                      ))}
                    </select>
                  </td>
                  <td className="px-5 py-3.5">
                    <Led color={isp.trial_over ? "amber" : STATUS_LED[isp.status]}>{isp.trial_over ? "Trial ended · locked" : STATUS_TEXT[isp.status]}</Led>
                  </td>
                  <td className="px-5 py-3.5 text-ink-2"><PaymentState isp={isp} /></td>
                  <td className="px-5 py-3.5 text-ink-2">
                    {new Date(isp.created_at).toLocaleDateString("en-KE", { timeZone: "Africa/Nairobi", day: "numeric", month: "short", year: "numeric" })}
                  </td>
                  <td className="px-5 py-3.5 text-right">
                    {isp.status === "suspended" ? (
                      <Button variant="secondary" className="h-8 px-3 text-sm" loading={busy === isp.id}
                        onClick={() => update(isp.id, { status: "active" })}>
                        Reactivate
                      </Button>
                    ) : (
                      <Button variant="danger" className="h-8 px-3 text-sm" loading={busy === isp.id}
                        onClick={() => update(isp.id, { status: "suspended" })}>
                        Suspend
                      </Button>
                    )}
                  </td>
                </tr>
                {openRow === isp.id && (
                  <tr><td colSpan={6} className="bg-surface-2/60 px-5 py-5">
                    <ISPDetail isp={isp} busy={busy === isp.id} onChange={(body) => update(isp.id, body)} />
                  </td></tr>
                )}
                </Fragment>
              ))}
            </tbody>
          </table>
          <div className="flex items-center justify-between border-t border-line px-5 py-3 text-sm text-muted">
            <span>{data.total} ISP{data.total === 1 ? "" : "s"}</span>
            <div className="flex items-center gap-2">
              <Button variant="ghost" className="h-8 px-3" disabled={page <= 1} onClick={() => setPage((p) => p - 1)}>Previous</Button>
              <span>Page {page} of {pages}</span>
              <Button variant="ghost" className="h-8 px-3" disabled={page >= pages} onClick={() => setPage((p) => p + 1)}>Next</Button>
            </div>
          </div>
        </div>
      )}
    </>
  );
}

type AddedISP = { isp: ISPRow; token: string };

/** Syltech staff add an ISP: the owner gets an email to choose a password; the link is shown once to share too. */
function AddISP({ tiers, onClose, onAdded }: { tiers: Tier[]; onClose: () => void; onAdded: () => void }) {
  const [form, setForm] = useState({ isp_name: "", owner_name: "", email: "", phone: "" });
  const [tierId, setTierId] = useState<number | "">("");
  const [paid, setPaid] = useState(false);
  const [trial, setTrial] = useState<number | null>(null);
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);
  const [added, setAdded] = useState<AddedISP | null>(null);
  useEffect(() => {
    api<{ trial_minutes: number }>("/platform/content/directory").then((d) => setTrial((t) => t ?? d.trial_minutes)).catch(() => setTrial((t) => t ?? 7200));
  }, []);
  const set = (k: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) => setForm((f) => ({ ...f, [k]: e.target.value }));

  async function submit(e: FormEvent) {
    e.preventDefault();
    setErrors({}); setFormError(""); setSaving(true);
    try {
      const body = { ...form, tier_id: tierId || null, paid, trial_minutes: paid || !trial ? null : trial, addons: ["sms", "vouchers", "reports"] };
      setAdded(await api<AddedISP>("/platform/isps", { method: "POST", body }));
      onAdded();
    } catch (err) {
      if (err instanceof ApiError) {
        const f = err.fieldErrors();
        if (err.code === "email_taken") f.email = err.message;
        setErrors(f);
        if (!Object.keys(f).length) setFormError(err.message);
      } else setFormError("Couldn't reach Syltech.");
    } finally { setSaving(false); }
  }

  if (added) return <InviteLink isp={added.isp} token={added.token} onDone={onClose} next />;
  return (
    <form onSubmit={submit} className="panel mb-6 flex flex-col gap-5 px-6 py-6" noValidate>
      <div>
        <h2 className="font-medium text-ink">Add an ISP</h2>
        <p className="mt-1 text-sm text-ink-2">Syltech creates the workspace and emails the owner a link to choose their password. You get the link too, to send by WhatsApp or SMS.</p>
      </div>
      {formError && <Alert>{formError}</Alert>}
      <div className="grid gap-4 sm:grid-cols-2">
        <TextField label="Business name" value={form.isp_name} onChange={set("isp_name")} error={errors.isp_name} placeholder="e.g. Kahawa Net" />
        <TextField label="Owner's name" value={form.owner_name} onChange={set("owner_name")} error={errors.owner_name} />
        <TextField label="Owner's email" type="email" value={form.email} onChange={set("email")} error={errors.email} />
        <TextField label="Phone" type="tel" value={form.phone} onChange={set("phone")} error={errors.phone} placeholder="0712 345 678" />
      </div>
      <label className="flex max-w-xs flex-col gap-1.5">
        <span className="text-sm font-medium text-ink">Plan</span>
        <select value={tierId} onChange={(e) => setTierId(e.target.value ? Number(e.target.value) : "")}
          className="h-10 rounded-lg border border-line-strong bg-surface px-3 text-ink focus:border-teal focus:outline-none">
          <option value="">The sign-up plan</option>
          {tiers.map((t) => <option key={t.id} value={t.id}>{t.name}</option>)}
        </select>
      </label>
      <fieldset className="flex flex-col gap-2">
        <legend className="mb-1 text-sm font-medium text-ink">Payment</legend>
        {([[false, "Free trial", "They use Syltech free until the trial ends, then they're locked until they pay."],
           [true, "Already paid", "They paid before (e.g. moving from another system). No trial; they carry on as normal."]] as const).map(([v, t, b]) => (
          <label key={t} className={cx("flex max-w-xl cursor-pointer gap-3 rounded-lg border px-3.5 py-2.5", paid === v ? "border-teal bg-teal-soft" : "border-line-strong")}>
            <input type="radio" name="paid" checked={paid === v} onChange={() => setPaid(v)} className="mt-1 accent-[var(--teal)]" />
            <span><span className="block text-sm font-medium text-ink">{t}</span><span className="block text-xs text-ink-2">{b}</span></span>
          </label>
        ))}
        {!paid && trial !== null && (
          <DurationField className="mt-2" label="Trial length" minutes={trial} onChange={setTrial}
            hint={trial ? "Minutes work too, for testing." : "0: no trial, and never locked."} />
        )}
      </fieldset>
      <div className="flex flex-wrap gap-3">
        <Button type="submit" loading={saving} disabled={!form.isp_name.trim() || !form.owner_name.trim() || !form.email.includes("@") || form.phone.replace(/\D/g, "").length < 9}>
          Add ISP and send invitation
        </Button>
        <Button type="button" variant="ghost" onClick={onClose}>Cancel</Button>
      </div>
    </form>
  );
}

function InviteLink({ isp, token, onDone, next }: { isp: ISPRow; token: string; onDone?: () => void; next?: boolean }) {
  const link = `${typeof window === "undefined" ? "" : window.location.origin}/join?t=${encodeURIComponent(token)}`;
  const [copied, setCopied] = useState(false);
  const text = `Your Syltech workspace for ${isp.name} is ready. Choose your password here: ${link}`;
  return (
    <section className="panel mb-6 flex flex-col gap-3 px-6 py-5" aria-live="polite">
      <h2 className="font-medium text-ink">Invitation sent to {isp.owner_email}</h2>
      <p className="text-sm text-ink-2">The link is shown only now. Share it if the email doesn&rsquo;t arrive. It works once and expires in 3 days.</p>
      <div className="flex items-center gap-2 rounded-lg border border-line bg-page px-3 py-2">
        <code className="min-w-0 flex-1 truncate text-sm text-ink">{link}</code>
        <Button variant="secondary" className="h-8 px-3" onClick={() => navigator.clipboard?.writeText(link).then(() => setCopied(true)).catch(() => {})}>
          {copied ? <Check size={15} /> : <Copy size={15} />} {copied ? "Copied" : "Copy"}
        </Button>
      </div>
      {next && (
        <div className="flex flex-wrap items-center gap-3 rounded-lg border border-teal bg-teal-soft px-4 py-3">
          <p className="min-w-0 flex-1 text-sm text-ink"><strong>Step 1 of 5 done.</strong> Don&rsquo;t wait for them to sign in: add their router, payments and packages now.</p>
          <Link href={`/platform/isps/${isp.id}/setup` as never} className="inline-flex h-9 items-center gap-1.5 rounded-lg bg-teal px-3.5 text-sm font-medium text-teal-ink hover:bg-teal-hover">
            Next: their router <ArrowRight size={15} />
          </Link>
        </div>
      )}
      <div className="flex flex-wrap gap-3">
        <a href={`https://wa.me/?text=${encodeURIComponent(text)}`} target="_blank" rel="noopener noreferrer"
          className="inline-flex h-9 items-center rounded-lg border border-line-strong px-3.5 text-sm text-ink hover:border-ink/50">Share on WhatsApp</a>
        {onDone && <Button variant="ghost" className="h-9" onClick={onDone}>Done</Button>}
      </div>
    </section>
  );
}

type Setup = SetupProgress;

/** One ISP up close: how far its setup has got, its trial or payment, and a fresh invitation if needed. */
function ISPDetail({ isp, busy, onChange }: { isp: ISPRow; busy: boolean; onChange: (body: Record<string, unknown>) => void }) {
  const [setup, setSetup] = useState<Setup | null>(null);
  const [invite, setInvite] = useState<string | null>(null);
  const [extend, setExtend] = useState(1440);
  const [err, setErr] = useState("");
  useEffect(() => {
    api<Setup>(`/platform/isps/${isp.id}/setup`).then(setSetup).catch((e) => setErr(e instanceof ApiError ? e.message : "Couldn't load the setup."));
  }, [isp.id, isp.owner_joined]);
  async function reinvite() {
    setErr("");
    try { setInvite((await api<AddedISP>(`/platform/isps/${isp.id}/invite`, { method: "POST" })).token); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't send it."); }
  }
  const from = isp.trial_ends_at && !isp.trial_over ? new Date(isp.trial_ends_at).getTime() : Date.now();
  return (
    <div className="grid gap-6 lg:grid-cols-2">
      <div>
        <h3 className="label-mono">Setup</h3>
        {err && <div className="mt-2"><Alert>{err}</Alert></div>}
        {!setup ? <Spinner label="Loading setup" /> : (
          <>
            <ol className="mt-3 flex flex-col gap-2">
              {setup.stages.map((s, i) => (
                <li key={s.key} className={cx("flex items-center gap-2.5 text-sm", s.done ? "text-ink" : "text-muted")}>
                  {s.done ? <Check size={16} className="text-led-green" /> : <span className="ml-0.5 grid size-4 place-items-center rounded-full border border-line-strong font-mono text-[0.6rem]">{i + 1}</span>}
                  {s.title}
                  {!s.done && <span className="text-xs">({s.checks.filter((c) => !c.done).map((c) => c.label.toLowerCase()).join("; ")})</span>}
                </li>
              ))}
            </ol>
            <Link href={`/platform/isps/${isp.id}/setup` as never} data-tour="isp-setup-open"
              className="mt-4 inline-flex h-9 items-center gap-1.5 rounded-lg border border-line-strong px-3.5 text-sm text-ink hover:border-ink/50">
              {setup.complete ? "Open their setup" : <>Continue their setup · {remainingText(setup)}</>} <ArrowRight size={15} />
            </Link>
          </>
        )}
        {isp.owner_joined === false && (
          <div className="mt-4">
            {invite ? <InviteLink isp={isp} token={invite} /> : <Button variant="secondary" className="h-9" onClick={reinvite}>Send a new invitation</Button>}
          </div>
        )}
      </div>
      <div>
        <h3 className="label-mono">Payment</h3>
        <p className="mt-3 text-sm text-ink-2">
          {isp.paid_at ? <>Paid since {when(isp.paid_at)}. No trial applies.</>
            : !isp.trial_ends_at ? <>No trial: never locked.</>
            : isp.trial_over ? <>The free trial ended {when(isp.trial_ends_at)}. The dashboard is locked (billing and support still work) and the hotspot page isn&rsquo;t selling.</>
            : <>On a free trial until {when(isp.trial_ends_at)} ({left(isp.trial_ends_at)}). Locked then unless they pay.</>}
        </p>
        {!isp.paid_at && (
          <div className="mt-4 flex flex-col gap-4">
            <div>
              <Button loading={busy} onClick={() => onChange({ paid: true })}>Mark as paid</Button>
              <p className="mt-1.5 text-xs text-muted">Their first payment on an invoice does this by itself.</p>
            </div>
            <div className="flex flex-wrap items-end gap-3">
              <DurationField label={isp.trial_over ? "Give more time" : "Extend the trial by"} minutes={extend} onChange={setExtend} />
              <Button variant="secondary" loading={busy} disabled={!extend}
                onClick={() => onChange({ trial_ends_at: new Date(from + extend * 60000).toISOString() })}>
                {isp.trial_over ? "Unlock" : "Extend"}
              </Button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
