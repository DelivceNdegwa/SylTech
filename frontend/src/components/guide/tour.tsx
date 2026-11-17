"use client";

import { usePathname, useRouter } from "next/navigation";
import { createContext, useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ArrowLeft, Check, Lightbulb, MousePointerClick, X } from "lucide-react";

import { cx } from "@/components/ui";
import { api } from "@/lib/api";
import { useSession } from "@/lib/session";

import { CHAPTERS, type Chapter, type ChapterId, chaptersFor, PLATFORM_CHAPTERS, type Step } from "./chapters";
import { Mascot } from "./mascot";

type Mode =
  | { kind: "welcome" }
  | { kind: "menu" }
  | { kind: "step"; ch: ChapterId; i: number }
  | { kind: "done"; ch: ChapterId };

type Ctx = { open: () => void; active: boolean };
const TourContext = createContext<Ctx>({ open: () => {}, active: false });
export const useTour = () => useContext(TourContext);

const KEY = "syltech-tour";
const isDesktop = () => typeof window !== "undefined" && window.matchMedia("(min-width: 1024px)").matches;
const steps = (c: Chapter): Step[] => c.steps.filter((s) => !s.desktopOnly || isDesktop());

/** Wraps the dashboard (ISP or platform). Greets first-time users, remembers finished sections on the server.
 * Only the sections someone's role covers are offered. */
export function TourProvider({ children, scope = "isp" }: { children: React.ReactNode; scope?: "isp" | "platform" }) {
  const { user, isp } = useSession();
  const access = useMemo(() => (scope === "platform" ? user.platform_access ?? {} : isp?.access ?? null), [scope, user.platform_access, isp?.access]);
  const role = scope === "platform" ? user.platform_role : isp?.role;
  const list = useMemo(() => chaptersFor(scope === "platform" ? PLATFORM_CHAPTERS : CHAPTERS, access, role), [scope, access, role]);
  const workspace = scope === "platform" ? "the Syltech console" : isp?.name ?? "";
  const ready = scope === "platform" || Boolean(isp);
  const [done, setDone] = useState<string[]>(user.tour?.done ?? []);
  const [seen, setSeen] = useState(Boolean(user.tour?.seen));
  const [mode, setModeState] = useState<Mode | null>(null);

  const setMode = useCallback((m: Mode | null) => {
    setModeState(m);
    try { if (m?.kind === "step") sessionStorage.setItem(KEY, JSON.stringify(m)); else sessionStorage.removeItem(KEY); } catch { /* storage blocked */ }
  }, []);

  // Resume a tour interrupted by a reload; otherwise greet someone who has never seen the guide.
  useEffect(() => {
    if (!ready) return;
    try {
      const saved = JSON.parse(sessionStorage.getItem(KEY) ?? "null") as Mode | null;
      if (saved?.kind === "step" && list.some((c) => c.id === saved.ch)) { setModeState(saved); return; }
    } catch { /* ignore */ }
    if (!user.tour?.seen) {
      const t = setTimeout(() => setModeState({ kind: "welcome" }), 900);
      return () => clearTimeout(t);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [ready, user.tour?.seen]);

  const save = useCallback((ids: string[], dismissed = false) => {
    setSeen(true);
    api(scope === "platform" ? "/platform-auth/me/tour" : "/auth/me/tour", { method: "PUT", body: { done: ids, dismissed } }).catch(() => {});
  }, [scope]);

  const value = useMemo<Ctx>(() => ({ open: () => setMode(seen ? { kind: "menu" } : { kind: "welcome" }), active: mode !== null }), [seen, mode, setMode]);

  return (
    <TourContext.Provider value={value}>
      {children}
      {mode && ready && list.length > 0 && (
        <Tour list={list} scope={scope} mode={mode} setMode={setMode} done={done} firstName={user.full_name.split(" ")[0] || "there"} ispName={workspace}
          onStart={() => { if (!seen) save(done); }}
          onLater={() => { save(done, true); setMode(null); }}
          onChapterDone={(id) => { const next = done.includes(id) ? done : [...done, id]; setDone(next); save(next); }} />
      )}
    </TourContext.Provider>
  );
}

function Tour({ list, scope, mode, setMode, done, firstName, ispName, onStart, onLater, onChapterDone }: {
  list: Chapter[]; scope: "isp" | "platform"; mode: Mode; setMode: (m: Mode | null) => void; done: string[]; firstName: string; ispName: string;
  onStart: () => void; onLater: () => void; onChapterDone: (id: ChapterId) => void;
}) {
  const [mounted, setMounted] = useState(false);
  useEffect(() => setMounted(true), []);
  if (!mounted) return null;

  const start = (id: ChapterId) => { onStart(); setMode({ kind: "step", ch: id, i: 0 }); };
  let body: React.ReactNode;
  const chapter = (id: string) => list.find((c) => c.id === id);
  const first = list[0].id;
  if (mode.kind === "welcome") body = <Welcome ispName={ispName} platform={scope === "platform"} onGo={() => start(first)} onLater={onLater} />;
  else if (mode.kind === "menu") body = <Menu list={list} firstName={firstName} done={done} onPick={start} onStartOver={() => start(first)} onClose={() => setMode(null)} />;
  else if (mode.kind === "done") {
    const idx = list.findIndex((c) => c.id === mode.ch);
    const next = list.slice(idx + 1).find((c) => !done.includes(c.id)) ?? list[idx + 1];
    body = <Finished total={list.length} ch={chapter(mode.ch)!} next={next} doneCount={list.filter((c) => done.includes(c.id)).length} onNext={() => next && start(next.id)}
      onMenu={() => setMode({ kind: "menu" })} onClose={() => setMode(null)} />;
  } else {
    const c = chapter(mode.ch)!;
    const list = steps(c);
    const i = Math.min(mode.i, list.length - 1);
    body = <StepView key={`${c.id}:${i}`} step={list[i]} index={i} total={list.length} chapterTitle={c.title}
      onBack={i > 0 ? () => setMode({ kind: "step", ch: c.id, i: i - 1 }) : undefined}
      onNext={() => {
        if (i + 1 < list.length) setMode({ kind: "step", ch: c.id, i: i + 1 });
        else { onChapterDone(c.id); setMode({ kind: "done", ch: c.id }); }
      }}
      onClose={() => setMode(null)} />;
  }
  return createPortal(<div className="guide-root" data-theme-guide>{body}</div>, document.body);
}

/* ---- screens ---------------------------------------------------------------------------------------- */

function Modal({ children, label, onClose }: { children: React.ReactNode; label: string; onClose?: () => void }) {
  const box = useRef<HTMLDivElement>(null);
  useEffect(() => {
    box.current?.querySelector<HTMLElement>("[data-autofocus]")?.focus();
    const esc = (e: KeyboardEvent) => { if (e.key === "Escape") onClose?.(); };
    document.addEventListener("keydown", esc);
    return () => document.removeEventListener("keydown", esc);
  }, [onClose]);
  return (
    <div className="fixed inset-0 z-[80] grid place-items-end bg-[rgb(10_12_18/0.62)] p-0 sm:place-items-center sm:p-6" role="dialog" aria-modal="true" aria-label={label}>
      <div ref={box} className="guide-card guide-pop relative max-h-[92dvh] w-full overflow-y-auto rounded-t-2xl px-6 pb-7 pt-6 sm:max-w-lg sm:rounded-2xl sm:px-8">
        {onClose && (
          <button onClick={onClose} aria-label="Close the guide" className="absolute right-4 top-4 grid size-9 place-items-center rounded-full text-[var(--g-ink-2)] hover:bg-[var(--g-soft)] hover:text-[var(--g-ink)]">
            <X size={18} />
          </button>
        )}
        {children}
      </div>
    </div>
  );
}

function Welcome({ ispName, platform, onGo, onLater }: { ispName: string; platform: boolean; onGo: () => void; onLater: () => void }) {
  return (
    <Modal label="Your system guide" onClose={onLater}>
      <div className="flex flex-col items-center text-center">
        <Mascot mood="wave" size={132} className="mt-2" />
        <h2 className="mt-4 text-xl font-semibold text-[var(--g-ink)]">Hi, I&rsquo;m your system guide!</h2>
        <p className="mt-3 max-w-sm text-[var(--g-ink-2)]">
          I&rsquo;ll show you around <strong className="text-[var(--g-ink)]">{ispName}</strong> in short sections{platform
            ? ", covering the parts your role looks after."
            : <>, in the order you&rsquo;d set things up: routers, then speeds and packages, then customers and payments.</>}
        </p>
        <p className="mt-2 text-sm text-[var(--g-muted)]">About a minute each. Stop whenever you like.</p>
        <div className="mt-6 flex w-full flex-col gap-2.5">
          <button data-autofocus onClick={onGo} className="guide-btn">Show me around</button>
          <button onClick={onLater} className="guide-btn-quiet">Maybe later</button>
        </div>
        <p className="mt-4 text-xs text-[var(--g-muted)]">You can call me back any time from <strong>Take a tour</strong> in the menu.</p>
      </div>
    </Modal>
  );
}

function Menu({ list, firstName, done, onPick, onStartOver, onClose }: { list: Chapter[]; firstName: string; done: string[]; onPick: (id: ChapterId) => void; onStartOver: () => void; onClose: () => void }) {
  const finished = list.filter((c) => done.includes(c.id)).length;
  const firstOpen = list.find((c) => !done.includes(c.id));
  return (
    <Modal label="Choose a section" onClose={onClose}>
      <div className="flex items-center gap-4">
        <Mascot mood={finished === list.length ? "cheer" : "wave"} size={84} />
        <div>
          <h2 className="text-xl font-semibold text-[var(--g-ink)]">Glad to see you again, {firstName}!</h2>
          <p className="mt-1 text-sm text-[var(--g-ink-2)]">Which section would you like to explore?</p>
        </div>
      </div>
      <div className="mt-5 flex items-center gap-3 text-xs text-[var(--g-ink-2)]">
        <span className="h-1.5 flex-1 overflow-hidden rounded-full bg-[var(--g-soft)]">
          <span className="block h-full rounded-full bg-[var(--g-green)] transition-[width] duration-500" style={{ width: `${(finished / list.length) * 100}%` }} />
        </span>
        {finished} of {list.length} done
      </div>
      <ol className="mt-4 grid gap-2 sm:grid-cols-2">
        {list.map((c, n) => {
          const ok = done.includes(c.id);
          return (
            <li key={c.id}>
              <button onClick={() => onPick(c.id)} data-autofocus={c.id === firstOpen?.id ? true : undefined}
                className={cx("guide-chip flex h-full w-full items-start gap-3 rounded-xl px-3.5 py-3 text-left", ok && "guide-chip-done")}>
                <span className={cx("mt-0.5 grid size-7 shrink-0 place-items-center rounded-full text-xs font-semibold",
                  ok ? "bg-[var(--g-green)] text-[var(--g-green-ink)]" : "bg-[var(--g-soft)] text-[var(--g-ink)]")}>
                  {ok ? <Check size={15} strokeWidth={3} /> : n + 1}
                </span>
                <span className="min-w-0">
                  <span className="block font-medium text-[var(--g-ink)]">{c.title}</span>
                  <span className="block text-xs text-[var(--g-ink-2)]">{c.blurb}</span>
                </span>
              </button>
            </li>
          );
        })}
      </ol>
      <div className="mt-5 flex flex-col gap-2.5 sm:flex-row-reverse">
        <button onClick={onStartOver} className="guide-btn sm:flex-1">Start from the beginning</button>
        <button onClick={onClose} className="guide-btn-quiet sm:flex-1">Not now</button>
      </div>
    </Modal>
  );
}

function Finished({ total, ch, next, doneCount, onNext, onMenu, onClose }: {
  total: number; ch: Chapter; next?: Chapter; doneCount: number; onNext: () => void; onMenu: () => void; onClose: () => void;
}) {
  const all = doneCount >= total;
  return (
    <Modal label="Section finished" onClose={onClose}>
      <div className="flex flex-col items-center text-center">
        <div className="relative mt-2">
          <span className="guide-burst" aria-hidden>{Array.from({ length: 10 }, (_, k) => <i key={k} style={{ "--k": k } as React.CSSProperties} />)}</span>
          <Mascot mood="cheer" size={120} />
        </div>
        <h2 className="mt-4 text-xl font-semibold text-[var(--g-ink)]">{all ? "You've seen it all!" : "Nice work!"}</h2>
        <p className="mt-2 max-w-sm text-[var(--g-ink-2)]">
          {all ? "That's every section. I'm here under Take a tour whenever you need a refresher."
            : <>You finished <strong className="text-[var(--g-ink)]">{ch.title}</strong>. {doneCount} of {total} sections done.</>}
        </p>
        <div className="mt-6 flex w-full flex-col gap-2.5">
          {next && !all && <button data-autofocus onClick={onNext} className="guide-btn">Next: {next.title}</button>}
          <button data-autofocus={all ? true : undefined} onClick={all ? onClose : onMenu} className={all ? "guide-btn" : "guide-btn-quiet"}>
            {all ? "Back to work" : "Pick another section"}
          </button>
          {!all && <button onClick={onClose} className="guide-btn-quiet">I&rsquo;m done for now</button>}
        </div>
      </div>
    </Modal>
  );
}

/* ---- a step: spotlight + card ------------------------------------------------------------------------ */

type Box = { x: number; y: number; w: number; h: number };
const PAD = 8;

function visible(el: Element) {
  const r = el.getBoundingClientRect();
  if (r.width < 2 || r.height < 2) return false;
  const s = getComputedStyle(el);
  return s.visibility !== "hidden" && s.display !== "none";
}

function StepView({ step, index, total, chapterTitle, onBack, onNext, onClose }: {
  step: Step; index: number; total: number; chapterTitle: string;
  onBack?: () => void; onNext: () => void; onClose: () => void;
}) {
  const router = useRouter();
  const pathname = usePathname();
  const [el, setEl] = useState<HTMLElement | null>(null);
  const [primary, setPrimary] = useState(false); // found the first-choice target (click steps need it)
  const [searching, setSearching] = useState(Boolean(step.target));
  const [box, setBox] = useState<Box | null>(null);
  const [vw, setVw] = useState(() => window.innerWidth);
  const [vh, setVh] = useState(() => window.innerHeight);
  const card = useRef<HTMLDivElement>(null);
  const [cardH, setCardH] = useState(260);
  const nextRef = useRef(onNext);
  nextRef.current = onNext;

  // Go to the step's page.
  const [routePath, routeQuery] = (step.route ?? "").split("?");
  const onRoute = !step.route || pathname === routePath;
  useEffect(() => {
    if (!step.route) return;
    const here = window.location.pathname + window.location.search;
    if (pathname !== routePath || (routeQuery && !window.location.search.includes(routeQuery))) {
      if (here !== step.route) router.push(step.route as never);
    }
  }, [step.route, routePath, routeQuery, pathname, router]);

  // Find the element to point at (it may render a moment after navigation).
  useEffect(() => {
    if (!step.target || !onRoute) return;
    const names = Array.isArray(step.target) ? step.target : [step.target];
    let tries = 0;
    let found = false;
    setSearching(true);
    const id = window.setInterval(() => {
      tries += 1;
      for (let n = 0; n < names.length; n++) {
        const hit = Array.from(document.querySelectorAll<HTMLElement>(`[data-tour="${names[n]}"]`)).find(visible);
        // Prefer the first choice; accept a fallback only after giving the page time to render it.
        if (hit && (n === 0 || tries > 25)) {
          found = true;
          window.clearInterval(id);
          setPrimary(n === 0);
          setEl(hit);
          setSearching(false);
          const reduce = window.matchMedia("(prefers-reduced-motion: reduce)").matches;
          const r = hit.getBoundingClientRect();
          const tall = r.height > window.innerHeight * 0.6; // long lists: show their top, not their middle
          if (r.top < 70 || r.bottom > window.innerHeight * (window.innerWidth < 640 ? 0.5 : 0.8)) {
            hit.style.scrollMarginTop = "80px";
            hit.scrollIntoView({ block: tall ? "start" : "center", behavior: reduce ? "auto" : "smooth" });
          }
          return;
        }
      }
      if (tries > 100 && !found) { window.clearInterval(id); setSearching(false); }
    }, 100);
    return () => window.clearInterval(id);
  }, [step.target, onRoute]);

  // Follow the element as the page scrolls or resizes.
  useEffect(() => {
    if (!el) { setBox(null); return; }
    let raf = 0;
    let last = "";
    const tick = () => {
      if (!el.isConnected) { setBox(null); return; }
      const r = el.getBoundingClientRect();
      const key = `${r.x}|${r.y}|${r.width}|${r.height}|${window.innerWidth}|${window.innerHeight}`;
      if (key !== last) {
        last = key;
        // Clip to the screen, so a list taller than the window is outlined only where it can be seen.
        const top = Math.max(r.y - PAD, 6);
        const bottom = Math.min(r.y + r.height + PAD, window.innerHeight - 6);
        setBox({ x: r.x - PAD, y: top, w: r.width + PAD * 2, h: Math.max(0, bottom - top) });
        setVw(window.innerWidth);
        setVh(window.innerHeight);
      }
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(raf);
  }, [el]);

  // "Tap the button" steps: their own click moves the tour on.
  // While the button is still being found, show the "tap" instruction rather than flashing Continue.
  const waitClick = Boolean(step.click && (searching || (el && primary)));
  useEffect(() => {
    if (!waitClick || !el || !primary) return;
    const go = () => window.setTimeout(() => nextRef.current(), 60);
    el.addEventListener("click", go, { capture: true, once: true });
    return () => el.removeEventListener("click", go, { capture: true });
  }, [waitClick, el, primary]);

  useLayoutEffect(() => {
    if (!card.current) return;
    const ro = new ResizeObserver(() => setCardH(card.current?.offsetHeight ?? 260));
    ro.observe(card.current);
    return () => ro.disconnect();
  }, []);

  useEffect(() => {
    card.current?.querySelector<HTMLElement>("[data-autofocus]")?.focus({ preventScroll: true });
    const keys = (e: KeyboardEvent) => {
      if (e.key === "Escape") onClose();
      else if (e.key === "ArrowLeft" && onBack) onBack();
      else if (e.key === "ArrowRight" && !waitClick) onNext();
    };
    document.addEventListener("keydown", keys);
    return () => document.removeEventListener("keydown", keys);
  }, [onBack, onNext, onClose, waitClick]);

  const phone = vw < 640;
  const hole = box && !searching ? box : null;

  // Card position: beside a narrow target, otherwise below or above it; a sheet on phones.
  let style: React.CSSProperties;
  if (phone) {
    const top = hole ? hole.y + hole.h / 2 > vh * 0.52 : false;
    style = top ? { top: 10, left: 10, right: 10 } : { bottom: 10, left: 10, right: 10 };
  } else if (!hole) {
    style = { top: Math.max(24, (vh - cardH) / 2), left: (vw - 400) / 2, width: 400 };
  } else {
    const W = 380;
    const gap = 16;
    if (hole.w < 320 && hole.x + hole.w + gap + W < vw - 12) {
      style = { left: hole.x + hole.w + gap, top: Math.min(Math.max(12, hole.y), vh - cardH - 12), width: W };
    } else {
      const below = hole.y + hole.h + gap;
      const top = below + cardH < vh - 12 ? below : hole.y - gap - cardH > 12 ? hole.y - gap - cardH : Math.max(12, vh - cardH - 12);
      style = { top, left: Math.min(Math.max(12, hole.x + hole.w / 2 - W / 2), vw - W - 12), width: W };
    }
  }

  return (
    <>
      {/* dimmer with a hole; blocks clicks outside it (and inside it unless the step asks for a click) */}
      <div className="pointer-events-none fixed inset-0 z-[70]" aria-hidden>
        {hole ? (
          <>
            <div className="guide-hole" style={{ left: hole.x, top: hole.y, width: hole.w, height: hole.h }} />
            <div className="pointer-events-auto absolute inset-x-0 top-0" style={{ height: Math.max(0, hole.y) }} />
            <div className="pointer-events-auto absolute inset-x-0 bottom-0" style={{ top: hole.y + hole.h }} />
            <div className="pointer-events-auto absolute left-0" style={{ top: hole.y, height: hole.h, width: Math.max(0, hole.x) }} />
            <div className="pointer-events-auto absolute right-0" style={{ top: hole.y, height: hole.h, left: hole.x + hole.w }} />
            {!waitClick && <div className="pointer-events-auto absolute" style={{ left: hole.x, top: hole.y, width: hole.w, height: hole.h }} />}
          </>
        ) : (
          <div className="pointer-events-auto absolute inset-0 bg-[rgb(10_12_18/0.55)]" />
        )}
      </div>

      <div ref={card} role="dialog" aria-modal="true" aria-labelledby="guide-title"
        className={cx("guide-card guide-pop fixed z-[80] rounded-2xl px-5 pb-5 pt-4", phone && "max-h-[46dvh] overflow-y-auto")} style={style}>
        <div className="flex items-center gap-3">
          <span className="sr-only">{chapterTitle}, step {index + 1} of {total}</span>
          <div className="flex h-1.5 flex-1 gap-1" aria-hidden>
            {Array.from({ length: total }, (_, k) => (
              <span key={k} className={cx("h-full flex-1 rounded-full transition-colors duration-300", k <= index ? "bg-[var(--g-green)]" : "bg-[var(--g-soft)]")} />
            ))}
          </div>
          <button onClick={onClose} aria-label="Close the guide" className="grid size-8 place-items-center rounded-full text-[var(--g-ink-2)] hover:bg-[var(--g-soft)] hover:text-[var(--g-ink)]">
            <X size={17} />
          </button>
        </div>

        <div className="mt-3 flex items-start gap-3">
          <Mascot mood={step.mood} size={phone ? 54 : 68} className="shrink-0" />
          <div className="guide-bubble min-w-0 flex-1 rounded-xl px-4 py-3" aria-live="polite">
            <p className="label-mono text-[var(--g-green-text)]">{chapterTitle}</p>
            <h2 id="guide-title" className="mt-1 font-medium leading-snug text-[var(--g-ink)]">{step.title}</h2>
            <p className="mt-1 text-sm leading-relaxed text-[var(--g-ink-2)]">{step.body}</p>
            {step.list && (
              <ol className="mt-2 flex flex-col gap-1.5">
                {step.list.map((t, k) => (
                  <li key={t} className="flex items-start gap-2 text-sm text-[var(--g-ink)]">
                    <span className="grid size-5 shrink-0 place-items-center rounded-full bg-[var(--g-green)] text-[0.7rem] font-semibold text-[var(--g-green-ink)]">{k + 1}</span>{t}
                  </li>
                ))}
              </ol>
            )}
          </div>
        </div>

        {step.tip && (
          <p className="mt-3 flex gap-2 rounded-lg bg-[var(--g-tip)] px-3.5 py-2.5 text-sm text-[var(--g-tip-ink)]">
            <Lightbulb size={16} className="mt-0.5 shrink-0" aria-hidden /> <span><strong>Tip:</strong> {step.tip}</span>
          </p>
        )}

        <div className="mt-4 flex items-center gap-2">
          {onBack && (
            <button onClick={onBack} aria-label="Back" className="guide-btn-quiet grid !h-11 !w-11 shrink-0 place-items-center !p-0">
              <ArrowLeft size={18} />
            </button>
          )}
          {waitClick ? (
            <div className="flex flex-1 flex-col gap-2">
              <p className="guide-nudge inline-flex items-center gap-2 text-sm font-medium text-[var(--g-ink)]">
                <MousePointerClick size={17} aria-hidden /> {step.click}
              </p>
              <p className="text-xs text-[var(--g-muted)]">
                It only opens the form; nothing is saved.{" "}
                <button onClick={onNext} className="underline underline-offset-4 hover:text-[var(--g-ink)]">Continue without tapping</button>
              </p>
            </div>
          ) : (
            <button data-autofocus onClick={onNext} className="guide-btn flex-1">
              {index + 1 === total ? "Finish section" : "Continue"}
            </button>
          )}
        </div>
      </div>
    </>
  );
}
