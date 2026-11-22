"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useEffect, useState, type FormEvent } from "react";
import { Check, Minus } from "lucide-react";

import { minutesText } from "@/components/duration-field";
import { NewPassword } from "@/components/new-password";
import { AddonPicker, NO_ADDONS } from "@/components/addon-picker";
import { Alert, Button, Logo, TextField } from "@/components/ui";
import { api, ApiError, bandLabel, feeText, money, type Tariff, type Tier } from "@/lib/api";
import { safeNext } from "@/lib/next";

const FEATURE_LABELS: Record<string, string> = {
  pppoe: "PPPoE subscribers",
  hotspot: "Hotspot (shared Wi-Fi) customers",
  mpesa: "M-Pesa payments",
};

function limitText(n: number | null, one: string, many: string) {
  if (n === null) return `Unlimited ${many}`;
  return `${n} ${n === 1 ? one : many}`;
}

export default function SignupPage() {
  const router = useRouter();
  const [tier, setTier] = useState<Tier | null>(null);
  const [form, setForm] = useState({ isp_name: "", owner_name: "", email: "", phone: "", password: "" });
  // Every extra starts ticked: most ISPs want them, and each can be switched off here or later in Settings.
  const [addons, setAddons] = useState({ ...NO_ADDONS, sms: true, vouchers: true, reports: true });
  const [confirm, setConfirm] = useState("");
  const [pwOk, setPwOk] = useState(false);
  const [tariff, setTariff] = useState<Tariff>({ pppoe: [], hotspot: [] });
  const bands = tariff.pppoe;
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [signup, setSignup] = useState<{ open: boolean; trial_minutes: number } | null>(null);

  useEffect(() => {
    api<{ open: boolean; trial_minutes: number }>("/site/signup").then(setSignup).catch(() => setSignup({ open: true, trial_minutes: 0 }));
    api<Tier[]>("/tiers")
      .then((tiers) => setTier(tiers.find((t) => t.is_default_signup) ?? tiers[0] ?? null))
      .catch(() => setTier(null));
    api<Tariff>("/tariff").then(setTariff).catch(() => setTariff({ pppoe: [], hotspot: [] }));
  }, []);

  const set = (key: keyof typeof form) => (e: React.ChangeEvent<HTMLInputElement>) =>
    setForm((f) => ({ ...f, [key]: e.target.value }));

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setErrors({});
    setFormError("");
    setSubmitting(true);
    try {
      await api("/auth/register-isp", {
        method: "POST",
        body: { ...form, addons: Object.entries(addons).filter(([, on]) => on).map(([k]) => k) },
      });
      // e.g. they came from a guide's "contact support" link: take them there once the account exists
      router.replace((safeNext(new URLSearchParams(window.location.search).get("next")) ?? "/overview") as never);
    } catch (err) {
      if (err instanceof ApiError) {
        const fields = err.fieldErrors();
        if (err.code === "email_taken") fields.email = err.message;
        setErrors(fields);
        if (!Object.keys(fields).length) setFormError(err.message);
      } else {
        setFormError("Couldn't reach Syltech. Check your connection and try again.");
      }
      setSubmitting(false);
    }
  }

  const price = tier && Number(tier.price_monthly) > 0 ? `${tier.currency} ${Number(tier.price_monthly).toLocaleString()} a month` : "Free";

  return (
    <div className="grid min-h-dvh lg:grid-cols-[minmax(0,1fr)_minmax(0,0.85fr)]">
      <section className="flex flex-col px-5 py-8 sm:px-10 lg:px-16">
        <Logo />
        <div className="mx-auto flex w-full max-w-md flex-1 flex-col justify-center py-12">
          <h1 className="text-3xl font-semibold leading-[1.1] text-ink">Set up your ISP</h1>
          {signup && !signup.open ? (
            <div className="mt-6 flex flex-col gap-4">
              <p className="text-ink-2">
                Syltech is setting up new ISPs by invitation right now. Ask the Syltech team to create your workspace; you&rsquo;ll get an email with a link to choose your password.
              </p>
              <p className="text-sm text-ink-2">
                Got an invitation? Use the link in the email. Already using Syltech?{" "}
                <Link href="/login" className="font-medium text-teal underline-offset-4 hover:underline">Sign in</Link>
              </p>
            </div>
          ) : (
          <>
          <p className="mt-3 text-ink-2">
            Create a workspace for your business. You can add your MikroTik routers as soon as you&rsquo;re in.
            {signup?.trial_minutes ? <> Free for {minutesText(signup.trial_minutes)}, no payment details needed.</> : null}
          </p>

          <form onSubmit={onSubmit} className="mt-8 flex flex-col gap-5" noValidate>
            {formError && <Alert>{formError}</Alert>}
            <TextField label="Business name" placeholder="e.g. Kahawa Net" autoComplete="organization" required
              value={form.isp_name} onChange={set("isp_name")} error={errors.isp_name} />
            <TextField label="Your name" autoComplete="name" required
              value={form.owner_name} onChange={set("owner_name")} error={errors.owner_name} />
            <div className="grid gap-5 sm:grid-cols-2">
              <TextField label="Email" type="email" autoComplete="email" required
                value={form.email} onChange={set("email")} error={errors.email} />
              <TextField label="Phone" type="tel" inputMode="tel" placeholder="0712 345 678" autoComplete="tel" required
                value={form.phone} onChange={set("phone")} error={errors.phone} />
            </div>
            <NewPassword password={form.password} confirm={confirm} error={errors.password}
              onPassword={(v) => setForm((f) => ({ ...f, password: v }))} onConfirm={setConfirm} onValid={setPwOk}
              email={form.email} fullName={form.owner_name} />
            <fieldset className="mt-1">
              <legend className="text-sm font-medium text-ink">Optional extras</legend>
              <p className="mb-3 mt-0.5 text-sm text-muted">All on to start. Untick any you don&rsquo;t want; you can change them later in Settings.</p>
              <AddonPicker value={addons} onChange={setAddons} only={["sms", "vouchers", "reports"]} />
            </fieldset>
            <Button type="submit" loading={submitting} className="mt-1 h-11"
              disabled={!pwOk || !form.isp_name.trim() || !form.owner_name.trim() || !form.email.includes("@") || form.phone.replace(/\D/g, "").length < 9}>
              Create workspace
            </Button>
            <p className="-mt-2 text-xs text-muted">
              By creating a workspace you agree to the <Link href="/terms" className="underline underline-offset-2 hover:text-ink">terms of use</Link> and
              the <Link href="/privacy" className="underline underline-offset-2 hover:text-ink">privacy notice</Link>.
            </p>
            <p className="text-sm text-ink-2">
              Already using Syltech?{" "}
              <Link href="/login" className="font-medium text-teal underline-offset-4 hover:underline">
                Sign in
              </Link>
            </p>
          </form>
          </>
          )}
        </div>
      </section>

      <aside className="relative hidden overflow-hidden border-l border-line bg-surface px-14 py-16 text-sidebar-ink lg:flex lg:flex-col lg:justify-center">
        <SignalBackdrop />
        {tier ? (
          <div className="relative max-w-sm">
            <p className="text-sm text-sidebar-ink/80">Pay for what you serve</p>
            <h2 className="mt-1 text-3xl font-semibold tracking-tight text-ink">
              {bands.length && !Number(bands[0].per_subscriber) ? `From ${money(bands[0].monthly_fee, bands[0].currency)} a month` : bands.length ? "Priced per subscriber" : price === "Free" ? "No monthly fee" : price}
            </h2>
            <p className="mt-3">No limit on subscribers. Your monthly fee follows how many active customers you have: PPPoE and hotspot are priced separately, and a type you don&rsquo;t sell costs nothing.</p>
            {(["pppoe", "hotspot"] as const).filter((k) => tariff[k].length > 0).map((k) => (
              <table key={k} className="mt-6 w-full text-left text-[0.95rem]">
                <caption className="sr-only">Monthly fee by number of {k === "pppoe" ? "PPPoE customers" : "hotspot users"}</caption>
                <thead className="label-mono">
                  <tr><th scope="col" className="pb-2 font-normal">{k === "pppoe" ? "PPPoE customers" : "Hotspot users"}</th><th scope="col" className="pb-2 text-right font-normal">Per month</th></tr>
                </thead>
                <tbody>
                  {tariff[k].map((b) => (
                    <tr key={b.start} className="border-t border-ink/10">
                      <td className="py-2 font-mono text-ink">{bandLabel(b)}</td>
                      <td className="py-2 text-right font-mono text-ink">{feeText(b, b.currency)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            ))}
            <ul className="mt-6 space-y-3 text-[0.95rem]">
              <li className="text-ink">{limitText(tier.max_routers, "MikroTik router", "MikroTik routers")}</li>
              <li className="text-ink">{limitText(tier.max_staff, "team member", "team members")}</li>
            </ul>
            <ul className="mt-6 space-y-2.5 border-t border-ink/10 pt-6 text-sm">
              {Object.entries(FEATURE_LABELS).map(([key, label]) => {
                const on = !!tier.features?.[key];
                return (
                  <li key={key} className={on ? "flex items-center gap-2.5" : "flex items-center gap-2.5 text-sidebar-ink/50"}>
                    {on ? <Check size={16} className="text-led-green" aria-hidden /> : <Minus size={16} aria-hidden />}
                    {label}
                    <span className="sr-only">{on ? "included" : "not included"}</span>
                  </li>
                );
              })}
            </ul>
            <p className="mt-8 text-sm text-sidebar-ink/70">Upgrade any time as your network grows.</p>
          </div>
        ) : (
          <p className="relative max-w-sm text-lg text-ink">Routers, subscribers and M-Pesa payments for your ISP, in one place.</p>
        )}
      </aside>
    </div>
  );
}

/** Quiet field of signal bars behind the plan panel. */
function SignalBackdrop() {
  const cols = 14;
  return (
    <div className="pointer-events-none absolute inset-x-0 bottom-0 flex h-56 items-end justify-between gap-2 px-8 opacity-[0.06]" aria-hidden>
      {Array.from({ length: cols }, (_, i) => (
        <span key={i} className="w-full rounded-t-sm bg-ink" style={{ height: `${20 + ((i * 37) % 80)}%` }} />
      ))}
    </div>
  );
}
