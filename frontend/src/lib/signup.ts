"use client";

import { useEffect, useState } from "react";

type Signup = { open: boolean; trial_minutes: number };
let cached: Signup | null = null;
let pending: Promise<Signup> | null = null;

/** Whether the public ISP sign-up is open (Platform → Site content → ISP sign-up). Fetched once per page load.
 *  `null` while unknown: callers hide sign-up links until then, so a closed sign-up never flashes. */
export function useSignup(): Signup | null {
  const [s, setS] = useState<Signup | null>(cached);
  useEffect(() => {
    if (cached) return;
    pending ??= fetch("/api/v1/site/signup").then((r) => (r.ok ? r.json() : { open: true, trial_minutes: 0 }))
      .catch(() => ({ open: true, trial_minutes: 0 }));
    let live = true;
    pending.then((v: Signup) => { cached = v; if (live) setS(v); });
    return () => { live = false; };
  }, []);
  return s;
}

export const useSignupOpen = () => useSignup()?.open === true;
