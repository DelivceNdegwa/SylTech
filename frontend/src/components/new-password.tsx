"use client";

import { useEffect, useState } from "react";
import { Check, Circle } from "lucide-react";

import { cx, TextField } from "@/components/ui";
import { api } from "@/lib/api";

type Checks = { length: boolean; not_numeric: boolean; not_common: boolean; not_personal: boolean };

/**
 * Password + confirm, with the rules ticking off as you type. Length and the match are checked here at once; the
 * rest asks the server (the same validators that run when the account is saved; nothing is stored), shortly after
 * typing stops. `onValid` tells the form whether it may submit.
 */
export function NewPassword({ password, confirm, onPassword, onConfirm, onValid, email = "", fullName = "", label = "Password", error }: {
  password: string; confirm: string; onPassword: (v: string) => void; onConfirm: (v: string) => void;
  onValid: (ok: boolean) => void; email?: string; fullName?: string; label?: string; error?: string;
}) {
  const [server, setServer] = useState<Checks | null>(null);
  const [checking, setChecking] = useState(false);

  useEffect(() => {
    setServer(null);
    if (password.length < 8) return;
    let alive = true;
    setChecking(true);
    const t = setTimeout(() => {
      api<Checks>("/auth/password-check", { method: "POST", body: { password, email, full_name: fullName } })
        .then((c) => alive && setServer(c))
        // can't check right now: let them continue, the server checks again on save
        .catch(() => alive && setServer({ length: true, not_numeric: true, not_common: true, not_personal: true }))
        .finally(() => alive && setChecking(false));
    }, 300);
    return () => { alive = false; clearTimeout(t); };
  }, [password, email, fullName]);

  const rules: [string, boolean | null][] = [
    ["At least 8 characters", password.length >= 8],
    ["Not only numbers", password ? !/^\d+$/.test(password) : null],
    ["Not a common password", server ? server.not_common : null],
    ["Not your name or email", server ? server.not_personal : null],
    ["Both passwords match", confirm ? confirm === password : null],
  ];
  const ok = rules.every(([, v]) => v === true);
  useEffect(() => onValid(ok), [ok, onValid]);

  return (
    <div className="flex flex-col gap-3">
      <TextField label={label} type="password" autoComplete="new-password" required value={password}
        onChange={(e) => onPassword(e.target.value)} error={error} aria-describedby="pw-rules" />
      <TextField label="Confirm password" type="password" autoComplete="new-password" required value={confirm}
        onChange={(e) => onConfirm(e.target.value)}
        error={confirm && password && !password.startsWith(confirm) && confirm !== password ? "Doesn't match the password above." : undefined} />
      <ul id="pw-rules" className="grid gap-x-4 gap-y-1 text-sm sm:grid-cols-2" aria-live="polite">
        {rules.map(([text, pass]) => (
          <li key={text} className={cx("flex items-center gap-2", pass ? "text-ink-2" : pass === false ? "text-danger-ink" : "text-muted")}>
            {pass ? <Check size={14} className="shrink-0 text-led-green" aria-hidden /> : <Circle size={9} className={cx("mx-[2.5px] shrink-0", checking && pass === null && password.length >= 8 && "animate-pulse")} aria-hidden />}
            <span>{text}<span className="sr-only">{pass ? ": done" : pass === false ? ": not yet" : ""}</span></span>
          </li>
        ))}
      </ul>
    </div>
  );
}
