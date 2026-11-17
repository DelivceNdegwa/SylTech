"use client";

import dynamic from "next/dynamic";
import { useState } from "react";

import { Drawer } from "@/components/customer-tickets";
import type { Spot } from "@/components/location-picker";
import { Alert, Button, cx, Spinner, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import type { RouterDetail } from "@/lib/routers";

const LocationPicker = dynamic(() => import("@/components/location-picker").then((m) => m.LocationPicker), {
  ssr: false, loading: () => <div className="grid h-64 place-items-center rounded-lg border border-line"><Spinner label="Loading the map" /></div>,
});

export const ROUTER_MODES = [
  { value: "both", title: "Hotspot and PPPoE", body: "Shared Wi-Fi and home connections." },
  { value: "hotspot", title: "Hotspot only", body: "Customers buy time or data on Wi-Fi." },
  { value: "pppoe", title: "PPPoE only", body: "Homes and businesses with their own login." },
] as const;

/** Everything about a router you can change, in one drawer: name, what it serves, where it is and how far it reaches. */
export function EditRouter({ r, onClose, onSaved }: { r: RouterDetail; onClose: () => void; onSaved: (next: RouterDetail) => void }) {
  const [name, setName] = useState(r.name);
  const [mode, setMode] = useState(r.mode);
  const [spot, setSpot] = useState<Spot>({ lat: r.latitude ?? null, lng: r.longitude ?? null, area: r.site,
    reachKm: Number(r.reach_km ?? 3), county: r.county, subcounty: r.subcounty, ward: r.ward });
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [errors, setErrors] = useState<Record<string, string>>({});

  async function save() {
    setBusy(true); setErr(""); setErrors({});
    try {
      const next = await api<RouterDetail>(`/routers/${r.id}`, { method: "PATCH", body: {
        name: name.trim(), mode, site: spot.area.trim(), reach_km: Math.round((spot.reachKm ?? 3) * 10) / 10,
        latitude: spot.lat, longitude: spot.lng } });
      onSaved(next); onClose();
    } catch (e) {
      if (e instanceof ApiError) { const f = e.fieldErrors(); setErrors(f); if (!Object.keys(f).length) setErr(e.message); }
      else setErr("Couldn't save. Check your connection and try again.");
    } finally { setBusy(false); }
  }

  return (
    <Drawer title={`Edit ${r.name}`} onClose={onClose}>
      <div className="flex flex-col gap-6">
        {err && <Alert>{err}</Alert>}
        <TextField label="Router name" value={name} onChange={(e) => setName(e.target.value)} error={errors.name} />
        <fieldset>
          <legend className="mb-2 text-sm font-medium text-ink">What does it serve?</legend>
          <div className="grid gap-2">
            {ROUTER_MODES.map((m) => (
              <label key={m.value} className={cx("cursor-pointer rounded-lg border px-3.5 py-2.5", mode === m.value ? "border-teal bg-teal-soft" : "border-line-strong hover:border-teal/50")}>
                <input type="radio" name="edit-mode" value={m.value} checked={mode === m.value} onChange={() => setMode(m.value)} className="sr-only" />
                <span className="block text-sm font-medium text-ink">{m.title}</span>
                <span className="block text-xs text-ink-2">{m.body}</span>
              </label>
            ))}
          </div>
          {mode !== r.mode && <p className="mt-2 text-xs text-muted">Customers already on this router keep their service; this only changes what you can add to it.</p>}
        </fieldset>
        <fieldset className="flex flex-col gap-2">
          <legend className="mb-1 text-sm font-medium text-ink">Location and reach</legend>
          <p className="text-xs text-ink-2">The shaded circle is how far the signal reaches: customers inside it find you on Syltech&rsquo;s map.</p>
          <LocationPicker value={spot} onChange={setSpot} reach areaLabel="Area name" height="h-64" mapLabel="Map: tap to move the router" />
        </fieldset>
        <div className="sticky bottom-0 -mx-5 flex gap-2 border-t border-line bg-page px-5 py-3">
          <Button onClick={save} loading={busy} disabled={name.trim().length < 2}>Save changes</Button>
          <Button variant="ghost" onClick={onClose} disabled={busy}>Cancel</Button>
        </div>
      </div>
    </Drawer>
  );
}
