"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useState, type FormEvent } from "react";

import { Alert, Button, Logo, TextField } from "@/components/ui";
import { api, ApiError, type User } from "@/lib/api";
import { safeNext } from "@/lib/next";
import { IfSignup } from "@/components/if-signup";

function LoginForm() {
  const router = useRouter();
  const params = useSearchParams();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState("");
  const [platformAccount, setPlatformAccount] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setError("");
    setSubmitting(true);
    try {
      await api<{ user: User }>("/auth/login", { method: "POST", body: { email, password } });
      router.replace((safeNext(params.get("next")) ?? "/overview") as never);
    } catch (err) {
      setPlatformAccount(err instanceof ApiError && err.code === "use_platform_login");
      setError(err instanceof ApiError ? err.message : "Couldn't reach Syltech. Check your connection and try again.");
      setSubmitting(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="mt-8 flex flex-col gap-5" noValidate>
      {platformAccount ? (
        <Alert tone="amber">
          This is a Syltech platform account.{" "}
          <Link href="/platform/login" className="font-medium underline underline-offset-4">Go to the platform sign-in</Link>.
        </Alert>
      ) : (
        error && <Alert>{error}</Alert>
      )}
      <TextField label="Email" type="email" autoComplete="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
      <TextField label="Password" type="password" autoComplete="current-password" required value={password} onChange={(e) => setPassword(e.target.value)} />
      <Link href="/forgot" className="-mt-3 self-end text-sm text-ink-2 underline-offset-4 hover:text-ink hover:underline">Forgot password?</Link>
      <Button type="submit" loading={submitting} className="mt-1 h-11">
        Sign in
      </Button>
      <IfSignup>
      <p className="text-sm text-ink-2">
        New to Syltech?{" "}
        <Link href={params.get("next") ? `/signup?next=${encodeURIComponent(params.get("next")!)}` : "/signup"} className="font-medium text-teal underline-offset-4 hover:underline">
          Set up your ISP
        </Link>
      </p>
      </IfSignup>
    </form>
  );
}

export default function LoginPage() {
  return (
    <div className="flex min-h-dvh flex-col px-5 py-8 sm:px-10">
      <Logo />
      <div className="mx-auto flex w-full max-w-sm flex-1 flex-col justify-center py-12">
        <div className="panel px-7 py-8">
        <h1 className="text-3xl font-semibold text-ink">Sign in</h1>
        <p className="mt-2 text-ink-2">Manage your routers, subscribers and payments.</p>
        <Suspense>
          <LoginForm />
        </Suspense>
        </div>
      </div>
    </div>
  );
}
