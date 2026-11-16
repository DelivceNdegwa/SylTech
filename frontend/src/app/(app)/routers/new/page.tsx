"use client";

import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState, type FormEvent } from "react";
import { ArrowLeft } from "lucide-react";

import { Alert, Button, cx, PageHeader, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { detourParams } from "@/lib/detour";
import { forget, type RouterDetail } from "@/lib/routers";
import { useSession } from "@/lib/session";

const MODES = [
  { value: "both", title: "Hotspot and PPPoE", body: "Shared Wi-Fi customers and home connections on one router." },
  { value: "hotspot", title: "Hotspot only", body: "Customers buy time or data on shared Wi-Fi." },
  { value: "pppoe", title: "PPPoE only", body: "Each home or business has its own login and speed." },
] as const;

export default function NewRouterPage() {
  const router = useRouter();
  const { reload } = useSession();
  const [name, setName] = useState("");
  const [site, setSite] = useState("");
  const [mode, setMode] = useState<(typeof MODES)[number]["value"]>("both");
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [formError, setFormError] = useState("");
  const [saving, setSaving] = useState(false);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    setErrors({});
    setFormError("");
    setSaving(true);
    try {
      const created = await api<RouterDetail>("/routers", { method: "POST", body: { name, site, mode } });
      reload();
      forget("routers");
      const { then, label } = detourParams();
      // On a detour, the router page offers "Continue" with this router already chosen.
      router.replace((then
        ? `/routers/${created.id}?then=${encodeURIComponent(then)}&for=${encodeURIComponent(label)}&with=router:${created.id}`
        : `/routers/${created.id}`) as never);
    } catch (err) {
      if (err instanceof ApiError) {
        const fields = err.fieldErrors();
        setErrors(fields);
        if (!Object.keys(fields).length) setFormError(err.message);
      } else setFormError("Couldn't reach Syltech. Check your connection and try again.");
      setSaving(false);
    }
  }

  return (
    <div className="max-w-2xl">
      <Link href="/routers" className="mb-6 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-ink">
        <ArrowLeft size={15} /> Routers
      </Link>
      <PageHeader title="Add a router" description="Name it the way your team talks about it. Next, you'll get a script to paste into the router." />

      <form data-tour="router-form" onSubmit={onSubmit} className="panel flex flex-col gap-6 px-6 py-6" noValidate>
        {formError && <Alert tone={formError.includes("plan") ? "amber" : "red"}>{formError}</Alert>}
        <div data-tour="router-name" className="grid gap-5 sm:grid-cols-2">
          <TextField label="Router name" placeholder="e.g. Kahawa West tower" required autoFocus
            value={name} onChange={(e) => setName(e.target.value)} error={errors.name} />
          <TextField label="Site or location" placeholder="Optional" hint="Where the router is installed."
            value={site} onChange={(e) => setSite(e.target.value)} error={errors.site} />
        </div>

        <fieldset data-tour="router-mode">
          <legend className="mb-2 text-sm font-medium text-ink">What will this router serve?</legend>
          <div className="grid gap-3 sm:grid-cols-3">
            {MODES.map((m) => (
              <label key={m.value}
                className={cx(
                  "cursor-pointer rounded-xl border px-4 py-3.5 transition-colors",
                  mode === m.value ? "border-teal bg-teal-soft shadow-[0_0_0_1px_var(--teal)]" : "border-line-strong hover:border-teal/50",
                )}>
                <input type="radio" name="mode" value={m.value} checked={mode === m.value}
                  onChange={() => setMode(m.value)} className="sr-only" />
                <span className="block font-medium text-ink">{m.title}</span>
                <span className="mt-1 block text-sm text-ink-2">{m.body}</span>
              </label>
            ))}
          </div>
        </fieldset>

        <div data-tour="router-save" className="flex flex-wrap items-center justify-between gap-3 border-t border-line pt-5">
          <p className="text-sm text-muted">Needs RouterOS 7 or newer.</p>
          <Button type="submit" loading={saving} disabled={name.trim().length < 2}>
            Create router and get script
          </Button>
        </div>
      </form>
    </div>
  );
}
