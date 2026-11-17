"use client";

import { useState } from "react";

import { LocationPicker, type Spot } from "@/components/location-picker";
import { Alert, Button } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { areaLine } from "@/lib/places";

/**
 * A router's location panel: where it is and how far it reaches. This is what puts the ISP on the public
 * "Internet near you" map (only with a router switched on and payments set up), and groups it by county and ward.
 */
type Props = {
  routerId: string; site: string; lat: number | null; lng: number | null; reachKm: number; canEdit: boolean;
  county?: string; subcounty?: string; ward?: string; onSaved: () => void;
};

export function LocationEditor({ routerId, site, lat, lng, reachKm, canEdit, county, subcounty, ward, onSaved }: Props) {
  const start: Spot = { lat, lng, area: site, reachKm: reachKm || 3, county, subcounty, ward };
  const [spot, setSpot] = useState<Spot>(start);
  const [base, setBase] = useState<Spot>(start);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [saved, setSaved] = useState(false);
  const dirty = spot.area.trim() !== base.area || spot.reachKm !== base.reachKm || spot.lat !== base.lat || spot.lng !== base.lng;

  async function save() {
    setBusy(true); setErr("");
    try {
      const r = await api<{ county: string; subcounty: string; ward: string }>(`/routers/${routerId}`, { method: "PATCH", body: {
        site: spot.area.trim(), reach_km: Math.round((spot.reachKm ?? 3) * 10) / 10,
        latitude: spot.lat, longitude: spot.lng } });
      const next = { ...spot, area: spot.area.trim(), county: r.county, subcounty: r.subcounty, ward: r.ward };
      setSpot(next); setBase(next); setSaved(true); onSaved();
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(false); }
  }

  return (
    <section className="panel" aria-labelledby="loc-h">
      <div className="px-5 pt-4">
        <h2 id="loc-h" className="font-medium">Location</h2>
        <p className="text-xs text-muted">
          {canEdit ? "Search a place, use your location, or tap the map, then set how far the signal reaches." : areaLine(spot) || "Where this router is and how far it reaches."}
          {" "}Customers nearby find you on Syltech&rsquo;s map.
        </p>
      </div>
      <div className="flex flex-col gap-4 px-5 py-4">
        <LocationPicker value={spot} onChange={(s) => { setSpot(s); setSaved(false); }} canEdit={canEdit} reach
          areaLabel="Area name" areaHint="Shown to customers and used to group outages by area." mapLabel="Map: tap to place the router" />
        {err && <Alert>{err}</Alert>}
        {canEdit && (
          <div className="flex items-center gap-3">
            <Button onClick={save} loading={busy} disabled={!dirty}>Save location</Button>
            {saved && !dirty && <span className="text-sm text-ink-2">Saved.</span>}
            {spot.lat === null && <span className="text-sm text-muted">No pin yet: this router isn&rsquo;t on the map.</span>}
          </div>
        )}
      </div>
    </section>
  );
}
