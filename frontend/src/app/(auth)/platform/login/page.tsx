"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useState, type FormEvent } from "react";
import { ShieldCheck } from "lucide-react";

import { Alert, Button, Logo, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";

function PlatformLoginForm() {
  const router = useRouter();
  const params = useSearchParams();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState(false);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setSubmitting(true);
    try {
      await api("/platform-auth/login", { method: "POST", body: { email, password } });
      const next = params.get("next");
      router.replace(next && next.startsWith("/platform/") && next !== "/platform/login" ? next : "/platform/overview");
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Couldn't reach Syltech. Check your connection and try again.");
      setSubmitting(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="mt-8 flex flex-col gap-5" noValidate>
      {error && <Alert>{error}</Alert>}
      <TextField label="Email" type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} />
      <TextField label="Password" type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
      <Link href="/platform/forgot" className="-mt-3 self-end text-sm text-ink-2 underline-offset-4 hover:text-ink hover:underline">Forgot password?</Link>
      <Button type="submit" loading={submitting} className="mt-1 h-11">
        Sign in to the console
      </Button>
    </form>
  );
}

export default function PlatformLoginPage() {
  return (
    <div className="flex min-h-dvh flex-col px-5 py-8 sm:px-10">
      <Logo />
      <div className="mx-auto flex w-full max-w-sm flex-1 flex-col justify-center py-12">
        <div className="panel px-7 py-8">
          <p className="label-mono flex items-center gap-2"><ShieldCheck size={14} aria-hidden /> Syltech staff only</p>
          <h1 className="mt-3 text-3xl font-semibold text-ink">Platform console</h1>
          <p className="mt-2 text-ink-2">ISPs, tariff and platform statistics. Sessions end when you close the browser.</p>
          <Suspense>
            <PlatformLoginForm />
          </Suspense>
        </div>
        <p className="mt-6 text-center text-sm text-muted">
          Running an ISP?{" "}
          <Link href="/login" className="text-ink-2 underline-offset-4 hover:text-ink hover:underline">Sign in to your dashboard</Link>
        </p>
      </div>
    </div>
  );
}
