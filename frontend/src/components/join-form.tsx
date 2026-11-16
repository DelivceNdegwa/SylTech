"use client";

import { useRouter, useSearchParams } from "next/navigation";
import { useEffect, useState, type FormEvent } from "react";

import { Alert, Button, Logo, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";

type Invite = { email: string; full_name: string; workspace: string; role: string };

/** The page an invitation link opens: who invited them, as what, and a password to finish. */
export function JoinForm({ scope }: { scope: "isp" | "platform" }) {
  const router = useRouter();
  const token = useSearchParams().get("t") ?? "";
  const base = scope === "platform" ? "/platform-auth/join" : "/auth/join";
  const [invite, setInvite] = useState<Invite | null>(null);
  const [bad, setBad] = useState("");
  const [password, setPassword] = useState("");
  const [again, setAgain] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (!token) { setBad("This link is incomplete. Open the whole link from your message."); return; }
    api<Invite>(`${base}?t=${encodeURIComponent(token)}`).then(setInvite)
      .catch((e) => setBad(e instanceof ApiError ? e.message : "Couldn't reach Syltech."));
  }, [base, token]);

  async function submit(e: FormEvent) {
    e.preventDefault();
    if (password !== again) { setErr("The two passwords don't match."); return; }
    setBusy(true); setErr("");
    try {
      await api(base, { method: "POST", body: { token, password } });
      router.replace(scope === "platform" ? "/platform/overview" : "/overview");
    } catch (e2) {
      setErr(e2 instanceof ApiError ? e2.message : "Couldn't reach Syltech.");
      setBusy(false);
    }
  }

  return (
    <div className="flex min-h-dvh flex-col px-5 py-8 sm:px-10">
      <Logo />
      <div className="mx-auto flex w-full max-w-sm flex-1 flex-col justify-center py-12">
        <div className="panel px-7 py-8">
          {bad ? (
            <>
              <h1 className="text-2xl font-semibold text-ink">This link doesn&rsquo;t work</h1>
              <p className="mt-2 text-ink-2">{bad}</p>
            </>
          ) : !invite ? <Spinner label="Checking your invitation" /> : (
            <>
              <p className="label-mono">{invite.workspace}</p>
              <h1 className="mt-3 text-2xl font-semibold text-ink">Welcome, {invite.full_name.split(" ")[0]}</h1>
              <p className="mt-2 text-ink-2">You&rsquo;ve been added as <strong className="font-medium text-ink">{invite.role}</strong>. Choose a password to finish; you&rsquo;ll sign in with <span className="text-ink">{invite.email}</span>.</p>
              <form onSubmit={submit} className="mt-6 flex flex-col gap-4" noValidate>
                {err && <Alert>{err}</Alert>}
                <input type="email" autoComplete="username" value={invite.email} readOnly hidden />
                <TextField label="Password" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)}
                  hint="At least 8 characters, not easy to guess." />
                <TextField label="Type it again" type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
                <Button type="submit" loading={busy} disabled={password.length < 8 || !again} className="mt-1 h-11">Set password and continue</Button>
              </form>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
