"use client";

import Link from "next/link";
import { useState } from "react";
import { ExternalLink, Pencil, Plus, Trash2 } from "lucide-react";

import { Alert, Button, cx, Led, PageHeader, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { usePoll } from "@/lib/routers";
import { fmtDate } from "@/lib/subscribers";

type Faq = { id: number; question: string; answer: string; audience: "isp" | "customer" | "both"; position: number; is_published: boolean; updated_at: string };
type Post = { id: number; slug: string; title: string; summary: string; category: string; is_published: boolean; published_at: string | null; updated_at: string; reading_minutes: number };
const AUDIENCE = { isp: "ISPs", customer: "Internet customers", both: "Everyone" };
const CATEGORY: Record<string, string> = { setup: "Setup guide", gotcha: "Gotcha", howto: "How-to", news: "News" };

export default function ContentPage() {
  const [tab, setTab] = useState<"guides" | "faqs">("guides");
  return (
    <>
      <PageHeader title="Site content" description="Guides and FAQs on the public website. Changes show on the site within seconds."
        actions={<a href="/" target="_blank" className="inline-flex h-10 items-center gap-2 rounded-lg border border-line-strong px-4 text-sm text-white hover:border-white/50"><ExternalLink size={15} /> View site</a>} />
      <div role="tablist" className="mb-5 flex gap-1 border-b border-line">
        {(["guides", "faqs"] as const).map((t) => (
          <button key={t} role="tab" aria-selected={tab === t} onClick={() => setTab(t)}
            className={cx("-mb-px border-b-2 px-4 py-2.5 text-sm", tab === t ? "border-white font-medium text-white" : "border-transparent text-ink-2 hover:text-white")}>
            {t === "guides" ? "Guides" : "FAQs"}
          </button>
        ))}
      </div>
      {tab === "guides" ? <GuidesTab /> : <FaqsTab />}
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
                <td className="px-5 py-3.5"><Link href={`/platform/content/guides/${p.id}`} className="font-medium text-white hover:text-teal">{p.title}</Link><div className="font-mono text-xs text-muted">/guides/{p.slug}</div></td>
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
              <p className="font-medium text-white">{f.question}</p>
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
          className="rounded-lg border border-line-strong bg-black px-3.5 py-2.5 text-base text-ink focus:border-teal focus:outline-none focus:ring-3 focus:ring-teal/20" />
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
