"use client";

import { useEffect, useRef, useState } from "react";
import { History, RotateCcw } from "lucide-react";

import { Alert, Button, cx, SectionIntro, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { useSession } from "@/lib/session";

type Template = { key: string; title: string; help: string; body: string; is_default: boolean; placeholders: Record<string, string>; required: string[]; updated_at: string | null; updated_by: string };
type Version = { id: number; saved_at: string; note: string; body: string; saved_by: string };

const when = (iso: string) => new Date(iso).toLocaleString("en-KE", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });

/** Platform → Settings → Router setup: the scripts ISPs paste and the hotspot sign-in page, editable without a
 * code change. Checked before saving, previewed with sample values, every version kept (backend: routers/setup_api). */
export default function RouterSetupPage() {
  const { user } = useSession();
  const canEdit = user.platform_access?.router_setup === "write";
  const [list, setList] = useState<Template[] | null>(null);
  const [key, setKey] = useState("routeros7");
  const [body, setBody] = useState("");
  const [note, setNote] = useState("");
  const [preview, setPreview] = useState<{ ok: boolean; text?: string; error?: string } | null>(null);
  const [history, setHistory] = useState<Version[] | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");
  const area = useRef<HTMLTextAreaElement>(null);
  const t = list?.find((x) => x.key === key);

  useEffect(() => { void api<Template[]>("/platform/router-setup").then(setList).catch(() => setErr("Couldn't load the templates.")); }, []);
  useEffect(() => { if (t) { setBody(t.body); setHistory(null); setMsg(""); setErr(""); setNote(""); } }, [key, t?.updated_at]);  // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!t) return;
    const h = setTimeout(() => {
      void api<{ ok: boolean; text?: string; error?: string }>(`/platform/router-setup/${key}/preview`, { method: "POST", body: { body } })
        .then(setPreview).catch(() => {});
    }, 400);
    return () => clearTimeout(h);
  }, [body, key, t]);

  function replace(next: Template) { setList((l) => l?.map((x) => (x.key === next.key ? next : x)) ?? null); }
  async function run(kind: string, fn: () => Promise<void>) {
    setBusy(kind); setErr(""); setMsg("");
    try { await fn(); } catch (e) { setErr(e instanceof ApiError ? e.message : "Something went wrong."); } finally { setBusy(null); }
  }
  const save = () => run("save", async () => {
    replace(await api<Template>(`/platform/router-setup/${key}`, { method: "PUT", body: { body, note } }));
    setMsg("Saved. Routers set up from now on use this version."); setNote("");
  });
  const reset = () => run("reset", async () => {
    replace(await api<Template>(`/platform/router-setup/${key}/reset`, { method: "POST" })); setMsg("Back to the default.");
  });
  const loadHistory = () => run("history", async () => setHistory(await api<Version[]>(`/platform/router-setup/${key}/history`)));
  const restore = (v: Version) => run(`r${v.id}`, async () => {
    replace(await api<Template>(`/platform/router-setup/${key}/restore/${v.id}`, { method: "POST" }));
    setMsg(`Restored the version from ${when(v.saved_at)}.`); setHistory(null);
  });
  function insert(name: string) {
    const el = area.current; if (!el) return;
    const tag = `{{${name}}}`;
    const next = body.slice(0, el.selectionStart) + tag + body.slice(el.selectionEnd);
    setBody(next);
    requestAnimationFrame(() => { el.focus(); el.selectionStart = el.selectionEnd = el.selectionStart + tag.length; });
  }

  if (!list) return err ? <Alert>{err}</Alert> : <Spinner label="Loading" />;
  const dirty = t ? body !== t.body : false;

  return (
    <div className="flex flex-col gap-4">
      <SectionIntro title="Router setup" body="The scripts ISPs paste into their routers, and the hotspot sign-in page Syltech puts on them. Change them here if RouterOS needs a tweak, without waiting for a code change. A change applies to routers set up from then on." />
      <div className="flex flex-wrap gap-2" role="tablist">
        {list.map((x) => (
          <button key={x.key} role="tab" aria-selected={key === x.key} onClick={() => setKey(x.key)}
            className={cx("rounded-full border px-3.5 py-1.5 text-sm", key === x.key ? "border-ink bg-ink text-page" : "border-line-strong text-ink-2 hover:text-ink")}>
            {x.title}{!x.is_default && <span className="ml-1.5 text-xs opacity-70">changed</span>}
          </button>
        ))}
      </div>
      {t && (
        <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]">
          <section className="panel flex flex-col gap-3 px-5 py-4" aria-label="Template">
            <p className="text-sm text-ink-2">{t.help}</p>
            <p className="text-xs text-muted">{t.is_default ? "Using the default." : `Changed${t.updated_by ? ` by ${t.updated_by}` : ""}${t.updated_at ? ` on ${when(t.updated_at)}` : ""}.`}</p>
            {err && <Alert>{err}</Alert>}
            {msg && <Alert tone="teal">{msg}</Alert>}
            <textarea ref={area} value={body} onChange={(e) => setBody(e.target.value)} readOnly={!canEdit} spellCheck={false}
              aria-label={t.title} className="min-h-80 w-full rounded-lg border border-line-strong bg-page p-3 font-mono text-[0.75rem] leading-relaxed text-ink focus:border-teal focus:outline-none" />
            <div>
              <p className="text-xs text-muted">Placeholders Syltech fills in for each router{canEdit ? " (click to insert)" : ""}. Required ones are marked.</p>
              <ul className="mt-2 flex flex-col gap-1">
                {Object.entries(t.placeholders).map(([name, help]) => (
                  <li key={name} className="flex flex-wrap items-baseline gap-x-2 text-xs">
                    <button type="button" disabled={!canEdit} onClick={() => insert(name)}
                      className="rounded border border-line-strong px-1.5 py-0.5 font-mono text-ink hover:border-ink-2 disabled:cursor-default">{`{{${name}}}`}</button>
                    <span className="text-ink-2">{help}{t.required.includes(name) && <span className="text-warn-ink"> · required</span>}</span>
                  </li>
                ))}
              </ul>
            </div>
            {canEdit && (
              <div className="flex flex-col gap-3 border-t border-line pt-3">
                <TextField label="What changed (kept in the history)" value={note} maxLength={200} onChange={(e) => setNote(e.target.value)} placeholder="e.g. RouterOS 7.18 renamed a setting" />
                <div className="flex flex-wrap gap-2">
                  <Button loading={busy === "save"} disabled={!dirty || preview?.ok === false} onClick={save}>Save</Button>
                  {dirty && <Button variant="ghost" onClick={() => setBody(t.body)}>Discard changes</Button>}
                  {!t.is_default && <Button variant="secondary" loading={busy === "reset"} onClick={reset}><RotateCcw size={15} /> Reset to default</Button>}
                  <Button variant="ghost" loading={busy === "history"} onClick={loadHistory}><History size={15} /> History</Button>
                </div>
              </div>
            )}
            {history && (
              <ul className="divide-y divide-line rounded-lg border border-line">
                {history.length === 0 ? <li className="px-3 py-2 text-sm text-muted">No saved versions yet: it&rsquo;s the default.</li> : history.map((v) => (
                  <li key={v.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2 text-sm">
                    <span><span className="text-ink">{when(v.saved_at)}</span><span className="text-muted"> · {v.saved_by || "Syltech"}{v.note ? ` · ${v.note}` : ""}</span></span>
                    {canEdit && <Button variant="ghost" className="h-8 text-sm" loading={busy === `r${v.id}`} onClick={() => restore(v)}>Restore</Button>}
                  </li>
                ))}
              </ul>
            )}
          </section>
          <section className="panel flex flex-col gap-2 px-5 py-4" aria-label="Preview" aria-live="polite">
            <p className="text-sm font-medium text-ink">Preview with sample values</p>
            <p className="text-xs text-muted">Real routers get their own keys and passwords; these samples are never real.</p>
            {preview?.ok === false && <Alert>{preview.error}</Alert>}
            <pre className="max-h-[36rem] overflow-auto whitespace-pre-wrap break-all rounded-lg bg-page p-3 font-mono text-[0.72rem] leading-relaxed text-ink-2">{preview?.ok ? preview.text : "…"}</pre>
          </section>
        </div>
      )}
    </div>
  );
}
