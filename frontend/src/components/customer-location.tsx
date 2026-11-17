"use client";

import dynamic from "next/dynamic";
import { useState } from "react";
import { MapPin, Navigation } from "lucide-react";

import type { Spot } from "@/components/location-picker";
import { Alert, Button, Spinner } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { areaLine } from "@/lib/places";
import { relative, type SubscriberDetail } from "@/lib/subscribers";

const LocationPicker = dynamic(() => import("@/components/location-picker").then((m) => m.LocationPicker), {
  ssr: false, loading: () => <div className="grid h-64 place-items-center rounded-lg border border-line"><Spinner label="Loading the map" /></div>,
});

/**
 * Where the customer is. Set it at sign-up, or later at their door: the installer taps "Use my location" on their
 * phone, nudges the pin, saves. Changing it never touches the router, so it's safe any time.
 */
export function CustomerLocation({ s, canLocate, onChange }: {
  s: SubscriberDetail; canLocate: boolean; onChange: (d: SubscriberDetail) => void;
}) {
  const from = (d: SubscriberDetail): Spot => ({ lat: d.latitude ?? null, lng: d.longitude ?? null, area: d.location,
    county: d.county, subcounty: d.subcounty, ward: d.ward });
  const [editing, setEditing] = useState(false);
  const [spot, setSpot] = useState<Spot>(from(s));
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const pinned = s.latitude != null && s.longitude != null;

  async function save() {
    setBusy(true); setErr("");
    try {
      const d = await api<SubscriberDetail>(`/subscribers/${s.id}/location`, { method: "PUT",
        body: { latitude: spot.lat, longitude: spot.lng, location: spot.area } });
      onChange(d); setSpot(from(d)); setEditing(false);
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save the location."); } finally { setBusy(false); }
  }

  return (
    <section className="panel px-5 py-4" aria-labelledby="cust-loc">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 id="cust-loc" className="font-medium">Location</h2>
          {pinned ? (
            <p className="mt-1 text-sm text-ink-2">
              <MapPin size={14} className="mr-1 inline -translate-y-px text-muted" aria-hidden />
              {s.location || "Pinned"}{areaLine(s) ? <span className="text-muted"> · {areaLine(s)}</span> : null}
              {s.located_at && <span className="block text-xs text-muted">Pinned {relative(s.located_at)}</span>}
            </p>
          ) : (
            <p className="mt-1 text-sm text-ink-2">{s.location ? `${s.location}. ` : ""}No pin yet. At their place? Use your phone&rsquo;s location to pin it exactly.</p>
          )}
        </div>
        {canLocate && !editing && (
          <Button variant={pinned ? "ghost" : "secondary"} onClick={() => { setSpot(from(s)); setEditing(true); }}>
            <Navigation size={15} aria-hidden /> {pinned ? "Update" : "Pin their location"}
          </Button>
        )}
      </div>
      {editing && (
        <div className="mt-4 flex flex-col gap-4">
          <LocationPicker value={spot} onChange={setSpot} areaLabel="Address" areaHint="Estate, building, house number: what an installer needs."
            height="h-64 sm:h-72" mapLabel="Map: tap to place the customer" />
          {err && <Alert>{err}</Alert>}
          <div className="flex items-center gap-2">
            <Button onClick={save} loading={busy}>Save location</Button>
            <Button variant="ghost" onClick={() => setEditing(false)} disabled={busy}>Cancel</Button>
          </div>
        </div>
      )}
    </section>
  );
}
