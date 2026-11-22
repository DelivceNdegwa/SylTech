"use client";

import Link from "next/link";
import { useState } from "react";
import { ExternalLink, Pencil, Plus, Trash2 } from "lucide-react";

import { DurationField, minutesText } from "@/components/duration-field";
import { Markdown } from "@/components/markdown";
import { Alert, Button, cx, Led, PageHeader, SelectField, Spinner, TextField, Toggle } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { fmtDate } from "@/lib/subscribers";

type Faq = { id: number; question: string; answer: string; audience: "isp" | "customer" | "both"; position: number; is_published: boolean; updated_at: string };
type Post = { id: number; slug: string; title: string; summary: string; category: string; is_published: boolean; published_at: string | null; updated_at: string; reading_minutes: number };
const AUDIENCE = { isp: "ISPs", customer: "Internet customers", both: "Everyone" };
const CATEGORY: Record<string, string> = { setup: "Setup guide", gotcha: "Gotcha", howto: "How-to", news: "News" };

export default function ContentPage() {
  const [tab, setTab] = useState<"guides" | "faqs" | "search" | "signup" | "legal">("guides");
  return (
    <>
      <PageHeader title="Site content" description="Guides, FAQs, provider search and legal pages on the public website. Changes show on the site within seconds."
        actions={<a href="/" target="_blank" className="inline-flex h-10 items-center gap-2 rounded-lg border border-line-strong px-4 text-sm text-ink hover:border-ink/50"><ExternalLink size={15} /> View site</a>} />
      <div role="tablist" className="mb-5 flex gap-1 border-b border-line">
        {(["guides", "faqs", "search", "signup", "legal"] as const).map((t) => (
          <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}
            className={cx("-mb-px border-b-2 px-4 py-2.5 text-sm", tab === t ? "border-ink font-medium text-ink" : "border-transparent text-ink-2 hover:text-ink")}>
            {t === "guides" ? "Guides" : t === "faqs" ? "FAQs" : t === "search" ? "Provider search" : t === "signup" ? "ISP sign-up" : "Legal pages"}
          </button>
        ))}
      </div>
      {tab === "guides" ? <GuidesTab /> : tab === "faqs" ? <FaqsTab /> : tab === "search" ? <SearchTab /> : tab === "signup" ? <SignupTab /> : <LegalTab />}
    </>
  );
}

function GuidesTab() {
  const { data, error } = usePoll(() => api<Post[]>("/platform/content/posts"), 60000, [], "content-posts");
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading guides" />;
  return (
    <div className="flex flex-col gap-3">
      <div><Link href="/platform/content/guides/new" className="inline-flex h-10 items-center gap-2 rounded-lg bg-teal px-4 text-[0.9rem] font-semibold text-teal-ink"><Plus size={17} /> New guide</Link></div>
      <section className="panel overflow-x-auto">
        <table className="w-full min-w-[720px] text-left text-sm">
          <thead className="text-muted"><tr className="border-b border-line">
            <th scope="col" className="px-5 py-3 font-medium">Guide</th><th scope="col" className="px-5 py-3 font-medium">Type</th>
            <th scope="col" className="px-5 py-3 font-medium">Status</th><th scope="col" className="px-5 py-3 font-medium">Updated</th>
          </tr></thead>
          <tbody className="divide-y divide-line">
            {data.map((p) => (
              <tr key={p.id} className="hover:bg-teal-soft/40">
                <td className="px-5 py-3.5"><Link href={`/platform/content/guides/${p.id}`} className="font-medium text-ink hover:text-teal">{p.title}</Link><div className="font-mono text-xs text-muted">/guides/{p.slug}</div></td>
                <td className="px-5 py-3.5 text-ink-2">{CATEGORY[p.category] ?? p.category}</td>
                <td className="px-5 py-3.5"><Led color={p.is_published ? "green" : "off"}>{p.is_published ? "Published" : "Draft"}</Led></td>
                <td className="px-5 py-3.5 text-ink-2">{fmtDate(p.updated_at)}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </section>
    </div>
  );
}

function FaqsTab() {
  const { data, error, refresh } = usePoll(() => api<Faq[]>("/platform/content/faqs"), 60000, [], "content-faqs");
  const [editing, setEditing] = useState<Faq | "new" | null>(null);
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading FAQs" />;
  return (
    <div className="flex flex-col gap-3">
      {editing ? <FaqForm faq={editing === "new" ? null : editing} nextPosition={(data.at(-1)?.position ?? 0) + 10}
        onDone={() => { setEditing(null); refresh(); }} onCancel={() => setEditing(null)} />
        : <div><Button onClick={() => setEditing("new")}><Plus size={17} /> New question</Button></div>}
      <ul className="flex flex-col gap-1.5">
        {data.map((f) => (
          <li key={f.id} className="panel flex items-start gap-4 px-5 py-4">
            <div className="min-w-0 flex-1">
              <p className="font-medium text-ink">{f.question}</p>
              <p className="mt-1 line-clamp-2 text-sm text-ink-2">{f.answer}</p>
              <p className="mt-2 text-xs text-muted">{AUDIENCE[f.audience]} · order {f.position}{f.is_published ? "" : " · hidden"}</p>
            </div>
            <Button variant="ghost" className="h-8 px-2" onClick={() => setEditing(f)} aria-label={`Edit ${f.question}`}><Pencil size={15} /></Button>
            <Button variant="ghost" className="h-8 px-2" aria-label={`Delete ${f.question}`} onClick={async () => { await api(`/platform/content/faqs/${f.id}`, { method: "DELETE" }); refresh(); }}><Trash2 size={15} /></Button>
          </li>
        ))}
      </ul>
    </div>
  );
}

function FaqForm({ faq, nextPosition, onDone, onCancel }: { faq: Faq | null; nextPosition: number; onDone: () => void; onCancel: () => void }) {
  const [question, setQuestion] = useState(faq?.question ?? "");
  const [answer, setAnswer] = useState(faq?.answer ?? "");
  const [audience, setAudience] = useState(faq?.audience ?? "isp");
  const [position, setPosition] = useState(String(faq?.position ?? nextPosition));
  const [published, setPublished] = useState(faq?.is_published ?? true);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  async function save() {
    setBusy(true);
    setErr("");
    try {
      const body = { question, answer, audience, position: Number(position) || 0, is_published: published };
      await api(faq ? `/platform/content/faqs/${faq.id}` : "/platform/content/faqs", { method: faq ? "PUT" : "POST", body });
      onDone();
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't reach Syltech."); setBusy(false); }
  }
  return (
    <section className="panel flex flex-col gap-4 px-6 py-5">
      {err && <Alert>{err}</Alert>}
      <TextField label="Question" value={question} onChange={(e) => setQuestion(e.target.value)} />
      <label className="flex flex-col gap-1.5">
        <span className="text-sm font-medium text-ink">Answer</span>
        <textarea value={answer} onChange={(e) => setAnswer(e.target.value)} rows={4}
          className="rounded-lg border border-line-strong bg-page px-3.5 py-2.5 text-base text-ink focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/20" />
        <span className="text-sm text-muted">Plain text; **bold**, `code` and [links](https://…) work.</span>
      </label>
      <div className="grid gap-4 sm:grid-cols-3">
        <SelectField label="For" value={audience} onChange={(e) => setAudience(e.target.value as Faq["audience"])}>
          {Object.entries(AUDIENCE).map(([k, v]) => <option key={k} value={k}>{v}</option>)}
        </SelectField>
        <TextField label="Order" inputMode="numeric" value={position} onChange={(e) => setPosition(e.target.value.replace(/\D/g, ""))} hint="Lower shows first" />
        <label className="flex items-center gap-2.5 self-center text-sm text-ink"><input type="checkbox" checked={published} onChange={(e) => setPublished(e.target.checked)} className="size-4 accent-white" /> Show on the site</label>
      </div>
      <div className="flex gap-2"><Button loading={busy} disabled={question.trim().length < 5 || !answer.trim()} onClick={save}>{faq ? "Save" : "Add question"}</Button><Button variant="ghost" onClick={onCancel}>Cancel</Button></div>
    </section>
  );
}

type DirectoryFlags = { show_unhealthy: boolean; list_without_payments: boolean; open_signup: boolean; trial_minutes: number };

function useDirectory() {
  const { data, setData } = usePoll(() => api<DirectoryFlags>("/platform/content/directory"), 600000, [], "content-directory");
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  async function save(change: Partial<DirectoryFlags>) {
    setBusy(true); setErr("");
    try { setData(await api<DirectoryFlags>("/platform/content/directory", { method: "PUT", body: change })); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(false); }
  }
  return { data, busy, err, save };
}

/** Who customers can find on "Find your provider" and "Internet near you". */
function SearchTab() {
  const { data, busy, err, save } = useDirectory();
  return (
    <div className="flex max-w-2xl flex-col gap-4">
      <section className="panel px-5 py-5">
        <h2 className="font-medium text-ink">Who appears in the search</h2>
        <p className="mt-1 text-sm text-ink-2">An ISP is listed only when a customer who finds it can actually buy from it:</p>
        <ul className="mt-3 flex flex-col gap-1.5 text-sm text-ink-2">
          <li>· The workspace is active (not suspended, or locked after an unpaid trial).</li>
          <li>· At least one router is switched on.</li>
          <li>· A payment method is set up (an M-Pesa prompt or till/paybill). On the live site it must be a live account; sandbox accounts only count while testing.</li>
        </ul>
      </section>
      <section className="panel flex flex-col gap-5 px-5 py-5">
        {err && <Alert>{err}</Alert>}
        {!data ? <Spinner label="Loading" /> : (
          <>
            <Toggle checked={data.list_without_payments} disabled={busy} onChange={(v) => save({ list_without_payments: v })}
              label="List ISPs that haven't set up M-Pesa yet"
              hint="Their routers show on the map, so customers can find them and pay at the venue or with a voucher. Off: an ISP appears once customers can pay it online." />
            <Toggle checked={data.show_unhealthy} disabled={busy} onChange={(v) => save({ show_unhealthy: v })}
              label="Also show ISPs whose routers are all down"
              hint="Off by default: an ISP with every router offline right now is hidden until one comes back, so customers aren't sent somewhere that can't connect them." />
          </>
        )}
      </section>
    </div>
  );
}

/** Whether anyone can sign up as an ISP, and how long new ISPs try Syltech before paying. */
function SignupTab() {
  const { data, busy, err, save } = useDirectory();
  const [trial, setTrial] = useState<number | null>(null);
  const minutes = trial ?? data?.trial_minutes ?? 0;
  return (
    <div className="flex max-w-2xl flex-col gap-4">
      {err && <Alert>{err}</Alert>}
      {!data ? <Spinner label="Loading" /> : (
        <>
          <section className="panel px-5 py-5">
            <Toggle checked={data.open_signup} disabled={busy} onChange={(v) => save({ open_signup: v })}
              label="Anyone can sign up as an ISP"
              hint={data.open_signup
                ? "The sign-up page is open. You can also add ISPs yourself under ISPs → Add ISP."
                : "Sign-up is by invitation: the sign-up page tells visitors to contact Syltech, and you add ISPs under ISPs → Add ISP."} />
          </section>
          <section className="panel flex flex-col gap-4 px-5 py-5">
            <div>
              <h2 className="font-medium text-ink">Free trial</h2>
              <p className="mt-1 text-sm text-ink-2">
                New ISPs use Syltech free for this long. If they haven&rsquo;t paid when it ends, their dashboard is locked (except billing and support) and their hotspot page stops selling until they pay. Their routers keep running. Set 0 for no trial.
              </p>
            </div>
            <div className="flex flex-wrap items-end gap-3">
              <DurationField label="Trial length" minutes={minutes} onChange={setTrial} disabled={busy} />
              <Button loading={busy} disabled={trial === null || trial === data.trial_minutes}
                onClick={async () => { await save({ trial_minutes: minutes }); setTrial(null); }}>Save</Button>
            </div>
            <p className="text-sm text-muted">
              {data.trial_minutes ? `Now: ${minutesText(data.trial_minutes)}.` : "Now: no trial."} Applies to ISPs who sign up from now on; ones you add yourself can be given their own trial or marked as paid. Minutes are for testing.
            </p>
          </section>
        </>
      )}
    </div>
  );
}

type Legal = { kind: "privacy" | "terms"; title: string; body: string; is_published: boolean; version: number; updated_at: string; updated_by: string };

/** The privacy notice and terms: the client writes them; Syltech publishes them at /privacy and /terms. */
function LegalTab() {
  const { data, refresh } = usePoll(() => api<Legal[]>("/platform/content/legal"), 600000, [], "content-legal");
  const [kind, setKind] = useState<"privacy" | "terms">("privacy");
  if (!data) return <Spinner label="Loading" />;
  const page = data.find((p) => p.kind === kind);
  return (
    <div className="flex max-w-4xl flex-col gap-4">
      <p className="text-sm text-ink-2">Shown at <span className="font-mono">/privacy</span> and <span className="font-mono">/terms</span>, linked from the site footer, sign-up and the hotspot page once published. Have your legal adviser review the wording; the drafts are only an outline of what the system does.</p>
      <div className="flex gap-2">
        {data.map((p) => (
          <button key={p.kind} onClick={() => setKind(p.kind)} aria-pressed={kind === p.kind}
            className={cx("h-9 rounded-md border px-3.5 text-sm", kind === p.kind ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>
            {p.title} <span className="ml-1 text-xs opacity-70">{p.is_published ? "published" : "draft"}</span>
          </button>
        ))}
      </div>
      {page && <LegalEditor key={`${page.kind}:${page.version}:${page.updated_at}`} page={page} onSaved={refresh} />}
    </div>
  );
}

function LegalEditor({ page, onSaved }: { page: Legal; onSaved: () => void }) {
  const [title, setTitle] = useState(page.title);
  const [body, setBody] = useState(page.body);
  const [preview, setPreview] = useState(false);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const draft = body.includes("[DRAFT");
  async function save(publish: boolean) {
    setBusy(true); setErr("");
    try { await api(`/platform/content/legal/${page.kind}`, { method: "PUT", body: { title, body, is_published: publish } }); onSaved(); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); setBusy(false); }
  }
  return (
    <section className="panel flex flex-col gap-4 px-5 py-5">
      {err && <Alert>{err}</Alert>}
      {draft && <Alert tone="amber">This is still the draft outline. Replace every part in [brackets] with your own wording before publishing.</Alert>}
      <TextField label="Title" value={title} onChange={(e) => setTitle(e.target.value)} />
      <div className="flex items-center justify-between">
        <span className="text-sm font-medium text-ink">Text (Markdown: ## headings, - lists, **bold**)</span>
        <button className="text-sm text-ink-2 underline underline-offset-4 hover:text-ink" onClick={() => setPreview(!preview)}>{preview ? "Edit" : "Preview"}</button>
      </div>
      {preview ? <div className="rounded-md border border-line px-5 py-2"><Markdown source={body} /></div> : (
        <textarea value={body} onChange={(e) => setBody(e.target.value)} rows={22} spellCheck
          className="w-full rounded-md border border-line-strong bg-page px-3 py-2.5 font-mono text-sm text-ink focus:border-teal focus:outline-none" />
      )}
      <div className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-4">
        <span className="text-xs text-muted">{page.is_published ? `Published, version ${page.version}` : "Not published"} · saved {fmtDate(page.updated_at)}{page.updated_by ? ` by ${page.updated_by}` : ""}</span>
        <span className="flex gap-2">
          {page.is_published && <Button variant="ghost" loading={busy} onClick={() => save(false)}>Unpublish</Button>}
          <Button variant="secondary" loading={busy} onClick={() => save(page.is_published && !draft ? true : false)} disabled={page.is_published && draft}>Save</Button>
          <Button loading={busy} disabled={draft} onClick={() => save(true)}>{page.is_published ? "Publish changes" : "Publish"}</Button>
        </span>
      </div>
    </section>
  );
}
