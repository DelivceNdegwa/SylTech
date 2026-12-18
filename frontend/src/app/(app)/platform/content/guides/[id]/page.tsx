"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState } from "react";
import { ArrowLeft, ExternalLink } from "lucide-react";

import { Markdown } from "@/components/markdown";
import { Alert, Button, cx, SelectField, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { forget } from "@/lib/routers";
import { usePathParam } from "@/lib/route-param";

type Post = { id: number; slug: string; title: string; summary: string; body: string; category: string; tags: string; is_published: boolean };
const BLANK = { slug: "", title: "", summary: "", body: "## Before you start\n\n- \n\n## Steps\n\n1. \n", category: "setup", tags: "", is_published: false };

export default function GuideEditor() {
  const id = usePathParam("/platform/content/guides/");
  const isNew = id === "new";
  const nav = useRouter();
  const [post, setPost] = useState<Omit<Post, "id"> | null>(isNew ? BLANK : null);
  const [view, setView] = useState<"write" | "preview">("write");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [msg, setMsg] = useState("");
  const [busy, setBusy] = useState(false);
  useEffect(() => { if (!isNew) api<Post>(`/platform/content/posts/${id}`).then(setPost).catch(() => setMsg("Guide not found.")); }, [id, isNew]);
  if (!post) return msg ? <Alert>{msg}</Alert> : <Spinner label="Loading guide" />;
  const set = (k: keyof typeof BLANK) => (v: string | boolean) => setPost({ ...post, [k]: v });

  async function save(publish?: boolean) {
    if (!post) return;
    setBusy(true);
    setErrors({});
    setMsg("");
    try {
      const body = { ...post, is_published: publish ?? post.is_published };
      const saved = await api<Post>(isNew ? "/platform/content/posts" : `/platform/content/posts/${id}`, { method: isNew ? "POST" : "PUT", body });
      forget("content-posts");
      if (isNew) nav.replace(`/platform/content/guides/${saved.id}`);
      else { setPost(saved); setMsg(saved.is_published ? "Saved and live on the site." : "Saved as a draft."); }
    } catch (e) {
      if (e instanceof ApiError) { const f = e.fieldErrors(); setErrors(f); setMsg(Object.keys(f).length ? "" : e.message); }
    } finally { setBusy(false); }
  }

  async function remove() {
    await api(`/platform/content/posts/${id}`, { method: "DELETE" });
    forget("content-posts");
    nav.replace("/platform/content");
  }

  return (
    <div className="max-w-6xl">
      <Link href="/platform/content" className="mb-6 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink"><ArrowLeft size={15} /> Site content</Link>
      <div className="mb-5 flex flex-wrap items-center justify-between gap-3">
        <h1 className="text-2xl font-semibold text-ink">{isNew ? "New guide" : post.title}</h1>
        <div className="flex gap-2">
          {!isNew && post.is_published && <a href={`/guides/${post.slug}`} target="_blank" className="inline-flex h-10 items-center gap-2 rounded-lg border border-line-strong px-3.5 text-sm text-ink"><ExternalLink size={15} /> Open</a>}
          <Button variant="secondary" loading={busy} onClick={() => save(false)}>{post.is_published ? "Unpublish" : "Save draft"}</Button>
          <Button loading={busy} onClick={() => save(true)} disabled={post.title.length < 5 || post.summary.length < 10}>{post.is_published ? "Save" : "Publish"}</Button>
        </div>
      </div>
      {msg && <div className="mb-4"><Alert tone={msg.startsWith("Saved") ? "teal" : "red"}>{msg}</Alert></div>}
      <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_300px]">
        <section className="panel flex flex-col">
          <div className="flex items-center gap-1 border-b border-line px-3 pt-2" role="tablist">
            {(["write", "preview"] as const).map((v) => (
              <button key={v} role="tab" aria-selected={view === v} onClick={() => setView(v)}
                className={cx("-mb-px border-b-2 px-3 py-2 text-sm", view === v ? "border-ink text-ink" : "border-transparent text-ink-2")}>{v === "write" ? "Write" : "Preview"}</button>
            ))}
            <span className="ml-auto pb-2 text-xs text-muted">## heading · - list · 1. steps · **bold** · `code` · ``` block</span>
          </div>
          {view === "write" ? (
            <textarea value={post.body} onChange={(e) => set("body")(e.target.value)} spellCheck
              className="min-h-[560px] flex-1 resize-y bg-transparent px-5 py-4 font-mono text-sm leading-relaxed text-ink focus:outline-none" aria-label="Guide text (Markdown)" />
          ) : (
            <div className="min-h-[560px] px-6 py-4"><h2 className="text-2xl font-semibold text-ink">{post.title || "Untitled"}</h2><p className="mt-2 text-ink-2">{post.summary}</p><Markdown source={post.body} /></div>
          )}
          {errors.body && <p className="px-5 pb-3 text-sm text-led-red">{errors.body}</p>}
        </section>
        <aside className="flex flex-col gap-4">
          <section className="panel flex flex-col gap-4 px-5 py-5">
            <TextField label="Title" value={post.title} onChange={(e) => set("title")(e.target.value)} error={errors.title} />
            <label className="flex flex-col gap-1.5">
              <span className="text-sm font-medium text-ink">Summary</span>
              <textarea rows={3} value={post.summary} onChange={(e) => set("summary")(e.target.value)} className="rounded-lg border border-line-strong bg-page px-3 py-2 text-sm text-ink focus:border-teal focus:outline-none" />
              {errors.summary && <span className="text-sm text-led-red">{errors.summary}</span>}
            </label>
            <SelectField label="Type" value={post.category} onChange={(e) => set("category")(e.target.value)}>
              <option value="setup">Setup guide</option><option value="gotcha">Gotcha</option><option value="howto">How-to</option><option value="news">News</option>
            </SelectField>
            <TextField label="Tags" value={post.tags} onChange={(e) => set("tags")(e.target.value)} hint="Comma separated, e.g. winbox, hotspot" />
            <TextField label="Web address" value={post.slug} onChange={(e) => set("slug")(e.target.value.toLowerCase().replace(/[^a-z0-9-]/g, "-"))}
              error={errors.slug} hint="Leave empty to make one from the title" placeholder="auto" />
          </section>
          {!isNew && <button onClick={remove} className="self-start text-sm text-danger-ink hover:text-led-red">Delete guide</button>}
        </aside>
      </div>
    </div>
  );
}
