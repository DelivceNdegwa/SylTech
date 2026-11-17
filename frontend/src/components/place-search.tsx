"use client";

import { useEffect, useId, useRef, useState } from "react";
import { MapPin, Search } from "lucide-react";

import { cx, Spinner } from "@/components/ui";
import { ApiError } from "@/lib/api";
import { type Place, searchPlaces } from "@/lib/places";

/** Search box for places in Kenya ("Gachororo", "Juja Farm", "Thika Road Mall"): type, pick, the map flies there. */
export function PlaceSearch({ onPick, placeholder = "Search a place, estate or landmark", className }: {
  onPick: (p: Place) => void; placeholder?: string; className?: string;
}) {
  const [q, setQ] = useState("");
  const [items, setItems] = useState<Place[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [active, setActive] = useState(0);
  const [open, setOpen] = useState(false);
  const box = useRef<HTMLDivElement>(null);
  const list = useId();

  useEffect(() => {
    const term = q.trim();
    if (term.length < 2) { setItems(null); setErr(""); return; }
    let alive = true;
    const t = setTimeout(async () => {
      setBusy(true);
      try { const r = await searchPlaces(term); if (alive) { setItems(r); setErr(""); setActive(0); setOpen(true); } }
      catch (e) { if (alive) { setItems([]); setErr(e instanceof ApiError ? e.message : "Search isn't working right now."); } }
      finally { if (alive) setBusy(false); }
    }, 350);
    return () => { alive = false; clearTimeout(t); };
  }, [q]);

  useEffect(() => {
    const away = (e: PointerEvent) => { if (!box.current?.contains(e.target as Node)) setOpen(false); };
    document.addEventListener("pointerdown", away);
    return () => document.removeEventListener("pointerdown", away);
  }, []);

  function pick(p: Place) { onPick(p); setQ(p.name); setOpen(false); }

  return (
    <div ref={box} className={cx("relative", className)}>
      <label className="relative block">
        <span className="sr-only">Search for a place</span>
        <Search size={15} className="pointer-events-none absolute left-3 top-1/2 -translate-y-1/2 text-muted" aria-hidden />
        <input value={q} onChange={(e) => setQ(e.target.value)} onFocus={() => items && setOpen(true)} placeholder={placeholder}
          role="combobox" aria-expanded={open && Boolean(items?.length)} aria-controls={list} aria-autocomplete="list"
          onKeyDown={(e) => {
            if (!items?.length) return;
            if (e.key === "ArrowDown") { e.preventDefault(); setActive((a) => Math.min(a + 1, items.length - 1)); setOpen(true); }
            else if (e.key === "ArrowUp") { e.preventDefault(); setActive((a) => Math.max(a - 1, 0)); }
            else if (e.key === "Enter" && open) { e.preventDefault(); pick(items[active]); }
            else if (e.key === "Escape") setOpen(false);
          }}
          className="h-10 w-full rounded-lg border border-line-strong bg-page pl-9 pr-9 text-sm text-ink placeholder:text-muted/80 focus:border-teal focus:outline-none" />
        {busy && <span className="absolute right-3 top-1/2 -translate-y-1/2"><Spinner label="Searching" /></span>}
      </label>
      {open && items && (
        <ul id={list} role="listbox" className="absolute inset-x-0 top-full z-30 mt-1 max-h-72 overflow-auto rounded-lg border border-line-strong bg-surface py-1 shadow-[0_16px_40px_-16px_rgb(0_0_0/0.45)]">
          {err ? <li className="px-3.5 py-2.5 text-sm text-ink-2">{err}</li>
            : items.length === 0 ? <li className="px-3.5 py-2.5 text-sm text-ink-2">Nothing found in Kenya by that name. Try a nearby landmark, or tap the map.</li>
              : items.map((p, i) => (
                <li key={`${p.name}-${p.latitude}-${p.longitude}`} role="option" aria-selected={i === active}>
                  <button type="button" onMouseEnter={() => setActive(i)} onClick={() => pick(p)}
                    className={cx("flex w-full items-start gap-2.5 px-3.5 py-2 text-left text-sm", i === active && "bg-surface-2")}>
                    <MapPin size={15} className="mt-0.5 shrink-0 text-muted" aria-hidden />
                    <span className="min-w-0"><span className="block truncate text-ink">{p.name}</span>
                      <span className="block truncate text-xs text-muted">{[p.detail, p.county && !p.detail.includes(p.county) ? `${p.county} County` : ""].filter(Boolean).join(" · ")}</span></span>
                  </button>
                </li>
              ))}
        </ul>
      )}
    </div>
  );
}
