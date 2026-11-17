"use client";

import dynamic from "next/dynamic";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { useState, type FormEvent } from "react";
import { ArrowLeft } from "lucide-react";

import type { Spot } from "@/components/location-picker";
import { Alert, Button, cx, PageHeader, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { detourParams } from "@/lib/detour";
import { forget, type RouterDetail } from "@/lib/routers";
import { useSession } from "@/lib/session";

// The map library is big: load it only on this form, after the page shows.
const LocationPicker = dynamic(() => import("@/components/location-picker").then((m) => m.LocationPicker), {
  ssr: false, loading: () => <div className="grid h-72 place-items-center rounded-lg border border-line"><Spinner label="Loading the map" /></div>,
});

const MODES = [
  { value: "both", title: "Hotspot and PPPoE", body: "Shared Wi-Fi customers and home connections on one router." },
  { value: "hotspot", title: "Hotspot only", body: "Customers buy time or data on shared Wi-Fi." },
  { value: "pppoe", title: "PPPoE only", body: "Each home or business has its own login and speed." },
] as const;

export default function NewRouterPage() {
  const router = useRouter();
  const { reload } = useSession();
  const [name, setName] = useState("");
  const [spot, setSpot] = useState<Spot>({ lat: null, lng: null, area: "", reachKm: 3 });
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
      const created = await api<RouterDetail>("/routers", { method: "POST", body: {
        name, site: spot.area.trim(), mode,
        ...(spot.lat !== null ? { latitude: spot.lat, longitude: spot.lng, reach_km: Math.round((spot.reachKm ?? 3) * 10) / 10 } : {}) } });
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
        <div data-tour="router-name">
          <TextField label="Router name" placeholder="e.g. Kahawa West tower" required autoFocus
            value={name} onChange={(e) => setName(e.target.value)} error={errors.name} />
        </div>

        <fieldset data-tour="router-location" className="flex flex-col gap-2">
          <legend className="text-sm font-medium text-ink">Where is it? <span className="font-normal text-muted">Optional, you can set it later</span></legend>
          <p className="mb-1 text-sm text-ink-2">Standing next to it? Use your location. Otherwise search the area or tap the map. It puts you on Syltech&rsquo;s map for nearby customers and groups your network by county and ward.</p>
          <LocationPicker value={spot} onChange={setSpot} reach areaLabel="Area name" areaHint="What your team and customers call this place." height="h-64 sm:h-72" mapLabel="Map: tap to place the router" />
          {errors.site && <p className="text-sm text-danger-ink">{errors.site}</p>}
        </fieldset>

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
          <p className="text-sm text-muted">Works with RouterOS 6 and 7.</p>
          <Button type="submit" loading={saving} disabled={name.trim().length < 2}>
            Create router and get script
          </Button>
        </div>
      </form>
    </div>
  );
}
