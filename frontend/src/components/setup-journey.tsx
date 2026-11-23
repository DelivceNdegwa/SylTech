"use client";

/**
 * Getting an ISP online, step by step: the rail of steps (where you are, how many to go), the cheer when a step
 * is done, and the ISP's setup popup (opens at sign-in until every step is done; reopen from the header chip).
 * Staff use the same pieces on the platform's onboarding page.
 */
import Link from "next/link";
import { useCallback, useEffect, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ArrowLeft, ArrowRight, Check, X } from "lucide-react";

import { Mascot } from "@/components/guide/mascot";
import { useTour } from "@/components/guide/tour";
import { cx } from "@/components/ui";
import { api } from "@/lib/api";
import { useSession } from "@/lib/session";
import { remainingText, STAGE_COPY, type SetupProgress, type SetupStage, type StageKey } from "@/lib/setup";

/** The steps in a row: done ones ticked, the one on screen ringed, the rest numbered. */
export function StepRail({ progress, active, onPick }: { progress: SetupProgress; active: StageKey; onPick: (k: StageKey) => void }) {
  const pct = Math.round((progress.done / progress.total) * 100);
  return (
    <div data-tour="setup-rail" className="flex flex-col gap-3">
      <div className="flex items-baseline justify-between gap-3 text-sm">
        <span className="font-medium text-ink">Step {progress.stages.findIndex((s) => s.key === active) + 1} of {progress.total}</span>
        <span className={progress.complete ? "text-led-green" : "text-ink-2"}>{progress.done} done · {remainingText(progress)}</span>
      </div>
      <div className="h-1.5 overflow-hidden rounded-full bg-surface-2" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label="Setup progress">
        <div className="h-full rounded-full bg-teal transition-[width] duration-700 ease-out" style={{ width: `${pct}%` }} />
      </div>
      <ol className="grid grid-cols-5 gap-1.5">
        {progress.stages.map((s, i) => (
          <li key={s.key}>
            <button type="button" onClick={() => onPick(s.key)} aria-current={s.key === active ? "step" : undefined}
              className={cx("flex w-full flex-col items-center gap-1.5 rounded-lg px-1 py-2 text-center transition-colors hover:bg-surface-2",
                s.key === active && "bg-surface-2")}>
              <span className={cx("grid size-8 place-items-center rounded-full border font-mono text-xs transition-colors",
                s.done ? "border-teal bg-teal text-teal-ink" : s.key === active ? "border-ink text-ink" : "border-line-strong text-muted")}>
                {s.done ? <Check size={15} strokeWidth={3} /> : i + 1}
              </span>
              <span className={cx("text-xs leading-tight", s.done || s.key === active ? "text-ink" : "text-muted")}>{s.title}</span>
            </button>
          </li>
        ))}
      </ol>
    </div>
  );
}

/** A step's small checks, ticked as they're done. */
export function StageChecks({ stage }: { stage: SetupStage }) {
  return (
    <ul className="flex flex-col gap-2">
      {stage.checks.map((c) => (
        <li key={c.key} className={cx("flex items-start gap-2.5 text-sm", c.done ? "text-ink" : "text-ink-2")}>
          {c.done
            ? <span className="mt-0.5 grid size-4 shrink-0 place-items-center rounded-full bg-led-green text-page"><Check size={11} strokeWidth={3.5} /></span>
            : <span className="mt-0.5 size-4 shrink-0 rounded-full border border-line-strong" />}
          {c.label}
        </li>
      ))}
    </ul>
  );
}

/** A finished step: the mascot cheers, and the next step is one press away. */
export function Cheer({ stage, progress, who, onNext, onClose }: {
  stage: StageKey; progress: SetupProgress; who: "you" | "staff"; onNext?: () => void; onClose?: () => void;
}) {
  const copy = STAGE_COPY[stage];
  const next = progress.stages.find((s) => !s.done);
  return (
    <div className="flex flex-col items-center px-2 py-4 text-center" aria-live="polite">
      <div className="relative mt-2">
        <span className="guide-burst" aria-hidden>{Array.from({ length: 10 }, (_, k) => <i key={k} style={{ "--k": k } as React.CSSProperties} />)}</span>
        <Mascot mood="cheer" size={112} />
      </div>
      <h2 className="mt-4 text-xl font-semibold text-ink">{who === "you" ? copy.cheerYou : copy.cheerStaff}</h2>
      <p className="mt-2 max-w-sm text-ink-2">
        {progress.complete
          ? who === "you" ? "Every step is done. Customers can find you, buy and get online." : "Every step is done for this ISP."
          : <>{progress.done} of {progress.total} steps done. {remainingText(progress)}{next ? <>: next is <strong className="text-ink">{next.title}</strong>.</> : "."}</>}
      </p>
      <div className="mt-6 flex flex-wrap justify-center gap-3">
        {onNext && next && <button type="button" className="guide-btn" data-autofocus onClick={onNext}>Next: {next.title} <ArrowRight size={16} className="ml-1.5" /></button>}
        {onClose && <button type="button" className={next && onNext ? "guide-btn-quiet" : "guide-btn"} onClick={onClose}>{progress.complete ? "Done" : "Later"}</button>}
      </div>
    </div>
  );
}

/* ---- the ISP's setup popup ------------------------------------------------------------------------------ */

const OPEN_EVENT = "syl:setup-open";
const PROGRESS_EVENT = "syl:setup-progress";
export const openSetup = () => window.dispatchEvent(new Event(OPEN_EVENT));
const shownKey = (isp: string) => `syl-setup-shown:${isp}`;
const cheeredKey = (isp: string) => `syl-setup-cheered:${isp}`;
const read = (store: Storage, k: string) => { try { return store.getItem(k); } catch { return null; } };
const write = (store: Storage, k: string, v: string) => { try { store.setItem(k, v); } catch { /* storage blocked */ } };

function useMySetup(enabled: boolean) {
  const [progress, setProgress] = useState<SetupProgress | null>(null);
  const load = useCallback(() => {
    if (!enabled) return;
    api<SetupProgress>("/isp/setup").then((p) => {
      setProgress(p);
      window.dispatchEvent(new CustomEvent(PROGRESS_EVENT, { detail: p }));  // the header chip follows along
    }).catch(() => {});
  }, [enabled]);
  useEffect(() => {
    load();
    const t = setInterval(() => { if (document.visibilityState === "visible") load(); }, 30_000);
    return () => clearInterval(t);
  }, [load]);
  return { progress, load };
}

/** Owners and admins: opens once per sign-in while setup isn't finished, and cheers each step finished since. */
export function SetupPopup() {
  const { isp } = useSession();
  const tour = useTour();
  const enabled = Boolean(isp && ["owner", "admin"].includes(isp.role) && !isp.trial?.over);
  const { progress, load } = useMySetup(enabled);
  const [open, setOpen] = useState(false);
  const [page, setPage] = useState<{ kind: "stage"; key: StageKey } | { kind: "cheer"; key: StageKey } | null>(null);
  const [mounted, setMounted] = useState(false);
  useEffect(() => setMounted(true), []);

  const fresh = useCallback((p: SetupProgress) => {
    const cheered = (read(localStorage, cheeredKey(isp!.id)) ?? "").split(",").filter(Boolean);
    return p.stages.filter((s) => s.done && !cheered.includes(s.key) && s.key !== "business").map((s) => s.key);
  }, [isp]);

  const show = useCallback((p: SetupProgress) => {
    const news = fresh(p);
    setPage(news.length ? { kind: "cheer", key: news[news.length - 1] } : { kind: "stage", key: p.current ?? "live" });
    setOpen(true);
  }, [fresh]);

  // Once per sign-in (this browser tab session) while unfinished, after the tour has had its turn.
  useEffect(() => {
    if (!progress || !isp || tour.active || open) return;
    const news = fresh(progress);
    if (!progress.complete && !read(sessionStorage, shownKey(isp.id))) {
      write(sessionStorage, shownKey(isp.id), "1");
      const t = setTimeout(() => show(progress), 1200);
      return () => clearTimeout(t);
    }
    if (news.length) show(progress);  // a step finished while they were working: cheer it now
  }, [progress, isp, tour.active, open, fresh, show]);

  useEffect(() => {
    const h = () => { load(); if (progress) show(progress); };
    window.addEventListener(OPEN_EVENT, h);
    return () => window.removeEventListener(OPEN_EVENT, h);
  }, [load, progress, show]);

  const markCheered = useCallback(() => {
    if (!progress || !isp) return;
    write(localStorage, cheeredKey(isp.id), progress.stages.filter((s) => s.done).map((s) => s.key).join(","));
  }, [progress, isp]);
  const close = () => { markCheered(); setOpen(false); };

  if (!mounted || !open || !progress || !page) return null;
  const stage = progress.stages.find((s) => s.key === page.key)!;
  const idx = progress.stages.indexOf(stage);
  const copy = STAGE_COPY[stage.key];
  const href = stage.key === "router" && progress.routers[0] ? `/routers/${progress.routers[0].id}` : copy.href;
  return createPortal(
    <div className="guide-root">
      <SetupModal onClose={close}>
        {page.kind === "cheer" ? (
          <Cheer stage={page.key} progress={progress} who="you" onClose={close}
            onNext={() => { markCheered(); setPage({ kind: "stage", key: progress.current ?? "live" }); }} />
        ) : (
          <div className="flex flex-col gap-5">
            <div className="pr-8">
              <p className="label-mono text-muted">Get online with Syltech</p>
              <h2 className="mt-1 text-xl font-semibold text-ink">{isp!.name}</h2>
            </div>
            <StepRail progress={progress} active={stage.key} onPick={(k) => setPage({ kind: "stage", key: k })} />
            <div key={stage.key} className="guide-pop flex gap-4">
              <Mascot mood={stage.done ? "cheer" : copy.mood} size={76} className="shrink-0" />
              <div className="guide-bubble min-w-0 flex-1 rounded-xl px-4 py-3.5">
                <p className="font-medium text-ink">{stage.done ? `${stage.title}: done` : stage.title}</p>
                <p className="mt-1 text-sm text-ink-2">{copy.you}</p>
                <div className="mt-3"><StageChecks stage={stage} /></div>
              </div>
            </div>
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex gap-2">
                <button type="button" className="guide-btn-quiet px-3" disabled={idx === 0} aria-label="Previous step"
                  onClick={() => setPage({ kind: "stage", key: progress.stages[idx - 1].key })}><ArrowLeft size={16} /></button>
                <button type="button" className="guide-btn-quiet px-3" disabled={idx === progress.total - 1} aria-label="Next step"
                  onClick={() => setPage({ kind: "stage", key: progress.stages[idx + 1].key })}><ArrowRight size={16} /></button>
              </div>
              <div className="flex flex-wrap gap-2">
                <button type="button" className="guide-btn-quiet" onClick={close}>Later</button>
                {!stage.done && (
                  <Link href={href as never} className="guide-btn" data-autofocus onClick={close}>{copy.action}</Link>
                )}
              </div>
            </div>
          </div>
        )}
      </SetupModal>
    </div>,
    document.body,
  );
}

function SetupModal({ children, onClose }: { children: React.ReactNode; onClose: () => void }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    box.current?.querySelector<HTMLElement>("[data-autofocus]")?.focus();
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") onClose(); };
    document.addEventListener("keydown", esc);
    return () => document.removeEventListener("keydown", esc);
  }, [onClose]);
  return (
    <div className="fixed inset-0 z-[80] grid place-items-end bg-[rgb(10_12_18/0.62)] sm:place-items-center sm:p-6" role="dialog" aria-modal="true" aria-label="Setup steps">
      <div ref={box} className="guide-card guide-pop relative max-h-[92dvh] w-full overflow-y-auto rounded-t-2xl px-6 pb-7 pt-6 sm:max-w-xl sm:rounded-2xl sm:px-8">
        <button type="button" onClick={onClose} aria-label="Close" className="absolute right-4 top-4 grid size-9 place-items-center rounded-full text-ink-2 hover:bg-surface-2 hover:text-ink">
          <X size={18} />
        </button>
        {children}
      </div>
    </div>
  );
}

/** Header chip while setup isn't finished: "Setup 2/5", opens the popup. */
export function SetupChip() {
  const [progress, setProgress] = useState<SetupProgress | null>(null);
  useEffect(() => {
    const h = (e: Event) => setProgress((e as CustomEvent<SetupProgress>).detail);
    window.addEventListener(PROGRESS_EVENT, h);
    return () => window.removeEventListener(PROGRESS_EVENT, h);
  }, []);
  if (!progress || progress.complete) return null;
  return (
    <div className="mb-4 flex justify-end">
    <button type="button" data-tour="setup-chip" onClick={openSetup}
      className="inline-flex h-8 items-center gap-2 rounded-lg border border-line-strong px-2.5 text-sm text-ink hover:border-ink/50">
      <span className="relative size-4">
        <svg viewBox="0 0 20 20" className="size-4 -rotate-90" aria-hidden>
          <circle cx="10" cy="10" r="8" fill="none" stroke="var(--line-strong)" strokeWidth="3" />
          <circle cx="10" cy="10" r="8" fill="none" stroke="var(--teal)" strokeWidth="3" strokeLinecap="round"
            strokeDasharray={`${(progress.done / progress.total) * 50.3} 50.3`} />
        </svg>
      </span>
      Setup {progress.done}/{progress.total} · {remainingText(progress)}
    </button>
    </div>
  );
}
