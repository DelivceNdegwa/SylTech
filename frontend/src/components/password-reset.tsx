"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { useState, type FormEvent } from "react";

import { Alert, Button, Logo, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";

function Shell({ children }: { children: React.ReactNode }) {
  return (
    <div className="flex min-h-dvh flex-col px-5 py-8 sm:px-10">
      <Logo />
      <div className="mx-auto flex w-full max-w-sm flex-1 flex-col justify-center py-12">
        <div className="panel px-7 py-8">{children}</div>
      </div>
    </div>
  );
}

/** "Forgot password?": the same answer whether or not the email has an account. */
export function ForgotForm({ scope }: { scope: "isp" | "platform" }) {
  const [email, setEmail] = useState("");
  const [sent, setSent] = useState(false);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const login = scope === "platform" ? "/platform/login" : "/login";
  async function submit(e: FormEvent) {
    e.preventDefault();
    setBusy(true); setErr("");
    try {
      await api(scope === "platform" ? "/platform-auth/password/forgot" : "/auth/password/forgot", { method: "POST", body: { email: email.trim() } });
      setSent(true);
    } catch (e2) { setErr(e2 instanceof ApiError ? e2.message : "Couldn't reach Syltech."); } finally { setBusy(false); }
  }
  return (
    <Shell>
      <h1 className="text-2xl font-semibold text-ink">Forgot your password?</h1>
      {sent ? (
        <>
          <p className="mt-2 text-ink-2">If <span className="text-ink">{email}</span> has a Syltech {scope === "platform" ? "staff " : ""}account, a link to choose a new password is on its way. It works for one hour.</p>
          <p className="mt-2 text-sm text-muted">Nothing after a few minutes? Check spam, or ask your workspace owner to make sure your email is right.</p>
        </>
      ) : (
        <form onSubmit={submit} className="mt-6 flex flex-col gap-4" noValidate>
          <p className="text-ink-2">Enter the email you sign in with and we&rsquo;ll send you a link.</p>
          {err && <Alert>{err}</Alert>}
          <TextField label="Email" type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} />
          <Button type="submit" loading={busy} disabled={!email.includes("@")} className="h-11">Send the link</Button>
        </form>
      )}
      <Link href={login} className="mt-6 inline-block text-sm text-ink-2 underline-offset-4 hover:text-ink hover:underline">Back to sign in</Link>
    </Shell>
  );
}

/** Opened from the email: choose a new password, then straight in. */
export function ResetForm({ scope }: { scope: "isp" | "platform" }) {
  const router = useRouter();
  const token = useSearchParams().get("t") ?? "";
  const [password, setPassword] = useState("");
  const [again, setAgain] = useState("");
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  async function submit(e: FormEvent) {
    e.preventDefault();
    if (password !== again) { setErr("The two passwords don't match."); return; }
    setBusy(true); setErr("");
    try {
      await api(scope === "platform" ? "/platform-auth/password/reset" : "/auth/password/reset", { method: "POST", body: { token, password } });
      router.replace(scope === "platform" ? "/platform/overview" : "/overview");
    } catch (e2) { setErr(e2 instanceof ApiError ? e2.message : "Couldn't reach Syltech."); setBusy(false); }
  }
  return (
    <Shell>
      <h1 className="text-2xl font-semibold text-ink">Choose a new password</h1>
      <p className="mt-2 text-ink-2">You&rsquo;ll be signed out on other devices.</p>
      <form onSubmit={submit} className="mt-6 flex flex-col gap-4" noValidate>
        {err && <Alert>{err}</Alert>}
        <TextField label="New password" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)}
          hint="At least 8 characters, not easy to guess." />
        <TextField label="Type it again" type="password" autoComplete="new-password" value={again} onChange={(e) => setAgain(e.target.value)} />
        <Button type="submit" loading={busy} disabled={!token || password.length < 8 || !again} className="h-11">Save and sign in</Button>
      </form>
    </Shell>
  );
}
