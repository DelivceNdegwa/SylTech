"use client";

import { Fragment, useState, type ReactNode } from "react";
import { Check, Copy } from "lucide-react";

/**
 * Small, safe Markdown for guides: headings, paragraphs, lists, fenced code, inline code, bold,
 * italics and links. It builds React elements (never raw HTML), so nothing typed in the editor can
 * inject script into the page. Links are limited to http(s), mailto and site-relative paths.
 */
export function Markdown({ source, className }: { source: string; className?: string }) {
  return <div className={className}>{blocks(source)}</div>;
}

function blocks(src: string): ReactNode[] {
  const lines = src.replace(/\r\n/g, "\n").split("\n");
  const out: ReactNode[] = [];
  let i = 0;
  let key = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (!line.trim()) { i++; continue; }
    const fence = line.match(/^```(\w*)\s*$/);
    if (fence) {
      const body: string[] = [];
      i++;
      while (i < lines.length && !/^```\s*$/.test(lines[i])) body.push(lines[i++]);
      i++;
      out.push(<Code key={key++} code={body.join("\n")} lang={fence[1]} />);
      continue;
    }
    const h = line.match(/^(#{1,3})\s+(.*)$/);
    if (h) {
      const level = h[1].length;
      const text = inline(h[2]);
      const id = h[2].toLowerCase().replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
      out.push(level === 1 ? <h2 key={key++} id={id} className="mt-10 scroll-mt-24 text-2xl font-semibold text-white">{text}</h2>
        : level === 2 ? <h2 key={key++} id={id} className="mt-10 scroll-mt-24 text-xl font-semibold text-white">{text}</h2>
        : <h3 key={key++} id={id} className="mt-7 scroll-mt-24 text-lg font-medium text-white">{text}</h3>);
      i++;
      continue;
    }
    if (/^\s*([-*]|\d+\.)\s+/.test(line)) {
      const ordered = /^\s*\d+\./.test(line);
      const items: string[] = [];
      while (i < lines.length && /^\s*([-*]|\d+\.)\s+/.test(lines[i])) {
        items.push(lines[i].replace(/^\s*([-*]|\d+\.)\s+/, ""));
        i++;
      }
      const List = ordered ? "ol" : "ul";
      out.push(
        <List key={key++} className={(ordered ? "list-decimal" : "list-disc") + " mt-4 flex flex-col gap-1.5 pl-6 text-ink-2 marker:text-muted"}>
          {items.map((t, j) => <li key={j} className="pl-1 leading-relaxed">{inline(t)}</li>)}
        </List>,
      );
      continue;
    }
    const para: string[] = [];
    while (i < lines.length && lines[i].trim() && !/^(```|#{1,3}\s|\s*([-*]|\d+\.)\s)/.test(lines[i])) para.push(lines[i++]);
    out.push(<p key={key++} className="mt-4 leading-relaxed text-ink-2">{inline(para.join(" "))}</p>);
  }
  return out;
}

const SAFE_URL = /^(https?:\/\/|mailto:|\/(?!\/))/i;

function inline(text: string): ReactNode[] {
  // tokens: `code`, **bold**, *italic*, [text](url)
  const re = /(`[^`]+`|\*\*[^*]+\*\*|\*[^*]+\*|\[[^\]]+\]\([^)\s]+\))/g;
  const out: ReactNode[] = [];
  let last = 0;
  let k = 0;
  for (const m of text.matchAll(re)) {
    if (m.index! > last) out.push(<Fragment key={k++}>{text.slice(last, m.index)}</Fragment>);
    const t = m[0];
    if (t.startsWith("`")) out.push(<code key={k++} className="rounded bg-surface-2 px-1.5 py-0.5 font-mono text-[0.9em] text-white">{t.slice(1, -1)}</code>);
    else if (t.startsWith("**")) out.push(<strong key={k++} className="font-semibold text-white">{t.slice(2, -2)}</strong>);
    else if (t.startsWith("*")) out.push(<em key={k++}>{t.slice(1, -1)}</em>);
    else {
      const [, label, url] = t.match(/^\[([^\]]+)\]\(([^)\s]+)\)$/)!;
      out.push(SAFE_URL.test(url)
        ? <a key={k++} href={url} className="text-white underline decoration-white/30 underline-offset-4 hover:decoration-white" {...(url.startsWith("http") ? { target: "_blank", rel: "noopener noreferrer" } : {})}>{label}</a>
        : <Fragment key={k++}>{label}</Fragment>);
    }
    last = m.index! + t.length;
  }
  if (last < text.length) out.push(<Fragment key={k++}>{text.slice(last)}</Fragment>);
  return out;
}

function Code({ code, lang }: { code: string; lang: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <div className="group relative mt-4 overflow-hidden rounded-lg border border-line-strong bg-black">
      <div className="flex items-center justify-between border-b border-line px-3 py-1.5">
        <span className="font-mono text-[11px] text-muted">{lang || "terminal"}</span>
        <button onClick={async () => { try { await navigator.clipboard.writeText(code); setCopied(true); setTimeout(() => setCopied(false), 1500); } catch { /* blocked */ } }}
          className="inline-flex items-center gap-1 text-xs text-ink-2 hover:text-white" aria-label="Copy code">
          {copied ? <Check size={13} /> : <Copy size={13} />} {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre className="overflow-x-auto px-4 py-3 font-mono text-sm leading-relaxed text-[#e6e6e6]"><code>{code}</code></pre>
    </div>
  );
}
