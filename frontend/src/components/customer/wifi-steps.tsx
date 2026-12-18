"use client";

import { useState } from "react";
import { Check, Wifi } from "lucide-react";

import { cx } from "@/components/ui";

/* How to get a phone onto a provider's Wi-Fi: on the Wi-Fi page opened from the website, and in the customer's
 * account for a Wi-Fi login whose phone isn't linked yet (staff added them; their first sign-in links it). */

// Every Syltech hotspot answers on this name inside its own Wi-Fi (hotspot dns-name, docs/HOTSPOT_PORTAL.md).
const HOTSPOT_LOGIN = process.env.NEXT_PUBLIC_HOTSPOT_LOGIN || "http://login.wifi/login";

/** The provider's hotspot sign-in, from inside its Wi-Fi. With a username (it is also the password) the router signs
 * this device in straight away; without, it opens the Wi-Fi page. */
export function hotspotSignIn(slug: string, username?: string): string {
  if (slug.startsWith("demo-")) return `/dev/hotspot?join=${encodeURIComponent(slug)}`;
  if (!username) return HOTSPOT_LOGIN;
  const u = new URL(HOTSPOT_LOGIN);
  u.searchParams.set("username", username);
  u.searchParams.set("password", username);
  return u.toString();
}

/** Opened from the website rather than the Wi-Fi: how to connect, in order (mobile data off, find the Wi-Fi by its
 * name, connect, sign in), with a tick-off for each step so nobody has to guess what comes next. */
export function WifiSteps({ slug, name, wifi, username }: { slug: string; name: string; wifi: string; username?: string }) {
  const href = hotspotSignIn(slug, username);
  const [done, setDone] = useState(0);  // how many steps they've ticked
  const steps: { title: React.ReactNode; body: string }[] = [
    { title: "On a phone, turn off mobile data", body: "So your device signs in through the Wi-Fi. Turn it back on once you're online." },
    { title: <>Find the Wi-Fi called <span className="whitespace-nowrap">&ldquo;{wifi}&rdquo;</span></>, body: "Open your device's Wi-Fi settings and look for it in the list." },
    { title: "Connect to it", body: "Tap it. There's no password." },
    { title: "Sign in", body: username
      ? `A sign-in page opens by itself (or tap the “Sign in to network” notification). Open Login and type ${username}. The first time, that phone becomes yours.`
      : `A sign-in page opens by itself (or tap the “Sign in to network” notification). Choose a package and pay with M-Pesa or a voucher.` },
  ];
  return (
    <section className="mb-4 rounded-2xl border border-line-strong bg-surface px-4 py-4" aria-labelledby="howto">
      <p id="howto" className="font-medium text-ink">How to get online with {name}</p>
      <ol className="mt-3 flex flex-col gap-1">
        {steps.map((st, i) => {
          const ticked = i < done, current = i === done;
          return (
            <li key={i}>
              <button type="button" onClick={() => setDone(ticked ? i : i + 1)} aria-pressed={ticked}
                className={cx("flex w-full gap-3 rounded-xl px-2 py-2 text-left transition-colors", current && "bg-page")}>
                <span className={cx("mt-0.5 flex size-6 shrink-0 items-center justify-center rounded-full text-xs font-semibold transition-colors",
                  ticked ? "bg-led-green text-teal-ink" : current ? "bg-teal text-teal-ink" : "border border-line-strong text-ink-2")}>
                  {ticked ? <Check size={13} strokeWidth={3} /> : i + 1}
                </span>
                <span className={cx(ticked && "opacity-60")}>
                  <span className="block text-sm font-medium text-ink">{st.title}</span>
                  {!ticked && <span className="block text-sm text-ink-2">{st.body}</span>}
                </span>
              </button>
            </li>
          );
        })}
      </ol>
      <p className="mt-1 px-2 text-xs text-muted">Tap a step when you&rsquo;ve done it.</p>
      <a href={href} className={cx("mt-3 flex h-12 items-center justify-center gap-2 rounded-xl font-semibold transition-colors",
        done >= 3 ? "bg-teal text-teal-ink" : "border border-line-strong text-ink")}>
        <Wifi size={17} aria-hidden /> I&rsquo;m connected: sign in
      </a>
      <p className="mt-2 text-xs text-muted">This only works while you&rsquo;re connected to &ldquo;{wifi}&rdquo; with mobile data off.</p>
    </section>
  );
}
