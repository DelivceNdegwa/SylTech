"use client";

import { useState } from "react";
import { Wifi } from "lucide-react";

import { Alert, Button, cx, Led, TextField } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import { isAccessPoint, isSpare, type RouterDetail } from "@/lib/routers";

const MAX = 32;
const bytes = (s: string) => new TextEncoder().encode(s.trim()).length;

/**
 * A router's Wi-Fi: what each radio broadcasts right now, the name customers should see (the business Wi-Fi name
 * unless this router has its own), and a deliberate "Switch Wi-Fi on" when its radios are off. Only access-point
 * radios are touched (never a station-mode radio that may be the router's own internet).
 */
export function RouterWifi({ r, canEdit, onChange }: { r: RouterDetail; canEdit: boolean; onChange: (next: RouterDetail) => void }) {
  const [name, setName] = useState(r.wifi_name ?? "");
  const [busy, setBusy] = useState<"save" | "on" | null>(null);
  const [err, setErr] = useState("");
  const [sent, setSent] = useState(false);
  const aps = (r.radios ?? []).filter((x) => isAccessPoint(x) || isSpare(x));
  const others = (r.radios ?? []).filter((x) => !isAccessPoint(x) && !isSpare(x));
  const allOff = aps.length > 0 && aps.every((x) => x.disabled);
  const effective = (r.wifi_name || r.wifi_default || "").trim();
  const showing = aps.find((x) => !x.disabled)?.ssid;
  const dirty = name.trim() !== (r.wifi_name ?? "");

  async function push(switchOn: boolean) {
    setBusy(switchOn ? "on" : "save"); setErr("");
    try {
      onChange(await api<RouterDetail>(`/routers/${r.id}/wifi`, { method: "POST", body: { name: name.trim(), switch_on: switchOn } }));
      setSent(true);
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't update the Wi-Fi."); } finally { setBusy(null); }
  }

  return (
    <section className="panel px-5 py-4" aria-labelledby="wifi-h" data-tour="router-wifi">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 id="wifi-h" className="font-medium">Wi-Fi</h2>
          <p className="text-xs text-muted">The name customers see in their phone&rsquo;s Wi-Fi list. It tells them whose network this is.</p>
        </div>
        {showing && <span className="inline-flex items-center gap-1.5 text-sm text-ink"><Wifi size={15} aria-hidden /> {showing}</span>}
      </div>

      {(r.radios ?? []).length > 0 && (
        <ul className="mt-3 flex flex-col gap-1 text-sm">
          {aps.map((x) => (
            <li key={x.name} className="flex flex-wrap items-center gap-x-3">
              <Led color={x.disabled ? "off" : x.running ? "green" : "amber"}>{x.name}</Led>
              <span className={cx(x.disabled ? "text-muted" : "text-ink-2")}>{x.disabled ? "switched off" : `broadcasting “${x.ssid}”`}</span>
            </li>
          ))}
          {others.map((x) => (
            <li key={x.name} className="text-xs text-muted">{x.name}: used to connect this router ({x.mode}), so Syltech leaves it alone.</li>
          ))}
        </ul>
      )}
      {r.status === "online" && (r.radios ?? []).length === 0 && !r.wifi_error && (
        <p className="mt-3 text-sm text-muted">This router has no Wi-Fi radio (or Syltech hasn&rsquo;t read it yet).</p>
      )}
      {r.wifi_error && <div className="mt-3"><Alert tone="amber">{r.wifi_error}</Alert></div>}
      <HotspotStatus r={r} canEdit={canEdit} onChange={onChange} />
      <PppoeStatus r={r} canEdit={canEdit} onChange={onChange} />
      {err && <div className="mt-3"><Alert>{err}</Alert></div>}

      {canEdit && aps.length > 0 && (
        <div className="mt-4 flex flex-col gap-3 border-t border-line pt-4">
          <TextField label="Wi-Fi name" value={name} maxLength={40} placeholder={r.wifi_default || "Your business name"}
            onChange={(e) => { setName(e.target.value); setSent(false); }}
            hint={name.trim() ? `${bytes(name)} of ${MAX} characters. Leave empty to use your business Wi-Fi name (${r.wifi_default}).`
              : `Empty: uses your business Wi-Fi name, “${r.wifi_default}”. Add the area if you like, e.g. “${(r.wifi_default || "").slice(0, 18)} ${r.site || "Kawangware"}”.`}
            error={bytes(name) > MAX ? `Wi-Fi names can be at most ${MAX} characters.` : undefined} />
          <div className="flex flex-wrap items-center gap-2">
            {allOff ? (
              <Button loading={busy === "on"} disabled={bytes(name) > MAX} onClick={() => push(true)}><Wifi size={15} /> Switch Wi-Fi on as “{name.trim() || effective}”</Button>
            ) : (
              <Button loading={busy === "save"} disabled={bytes(name) > MAX || (!dirty && showing === effective)} onClick={() => push(false)}>
                {showing === effective && !dirty ? "Up to date" : `Broadcast “${name.trim() || effective}”`}
              </Button>
            )}
            {sent && <span className="text-sm text-ink-2">Sent to the router: it updates within a few seconds.</span>}
          </div>
          <p className="text-xs text-muted">Renaming makes phones see a new network: customers join it once. {allOff && "Switching on starts broadcasting from this router; customers then get its sign-in page once the hotspot is set up."}</p>
        </div>
      )}
    </section>
  );
}

/** Settings → General: the business Wi-Fi name every router uses unless it has its own, with "update all routers". */
export function BusinessWifiName({ current, businessName, canEdit, onSaved }: {
  current: string; businessName: string; canEdit: boolean; onSaved: () => Promise<void> | void;
}) {
  const [name, setName] = useState(current);
  const [busy, setBusy] = useState(false);
  const [msg, setMsg] = useState("");
  const [err, setErr] = useState("");
  const dirty = name.trim() !== current;

  async function save(applyAll: boolean) {
    setBusy(true); setErr(""); setMsg("");
    try {
      if (dirty) await api("/isp/current", { method: "PATCH", body: { wifi_name: name.trim() } });
      if (applyAll) await api("/routers/wifi/apply-all", { method: "POST" });
      await onSaved();
      setMsg(applyAll ? "Saved and sent to your routers. Each updates within a few seconds." : "Saved.");
    } catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't save."); } finally { setBusy(false); }
  }

  return (
    <section className="panel mt-4 flex flex-col gap-4 px-6 py-6" aria-labelledby="bwifi-h" data-tour="wifi-name">
      <div>
        <h2 id="bwifi-h" className="label-mono">Wi-Fi name</h2>
        <p className="mt-2 text-sm text-muted">What customers see in their phone&rsquo;s Wi-Fi list on your routers. A router can have its own (on its page), for example with the area added.</p>
      </div>
      {err && <Alert>{err}</Alert>}
      {msg && <Alert tone="teal">{msg}</Alert>}
      <TextField label="Business Wi-Fi name" value={name} maxLength={40} disabled={!canEdit} placeholder={businessName}
        onChange={(e) => { setName(e.target.value); setMsg(""); }}
        hint={name.trim() ? `${bytes(name)} of ${MAX} characters.` : `Empty: your business name, “${businessName}”.`}
        error={bytes(name) > MAX ? `Wi-Fi names can be at most ${MAX} characters.` : undefined} />
      {canEdit && (
        <div className="flex flex-wrap gap-2">
          <Button loading={busy} disabled={bytes(name) > MAX} onClick={() => save(true)}>{dirty ? "Save and update all routers" : "Update all routers"}</Button>
          {dirty && <Button variant="ghost" disabled={busy || bytes(name) > MAX} onClick={() => save(false)}>Save only</Button>}
        </div>
      )}
      <p className="text-xs text-muted">Renaming makes phones see a new network: customers join it once. Routers with their own name keep it.</p>
    </section>
  );
}


/** The hotspot Syltech sets up by itself once the router connects (nothing for the ISP to paste): its state, and
 * "Try again" when it stepped aside (e.g. after freeing wlan1) or failed. */
function HotspotStatus({ r, canEdit, onChange }: { r: RouterDetail; canEdit: boolean; onChange: (next: RouterDetail) => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  if (r.mode === "pppoe") return null;
  const state = r.hotspot_state ?? "";
  async function retry() {
    setBusy(true); setErr("");
    try { onChange(await api<RouterDetail>(`/routers/${r.id}/hotspot`, { method: "POST" })); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't start the hotspot setup."); } finally { setBusy(false); }
  }
  return (
    <div className="mt-4 border-t border-line pt-4" data-tour="router-hotspot">
      <p className="text-sm font-medium text-ink">Hotspot</p>
      <p className="mt-1 flex items-start gap-2 text-sm text-ink-2">
        <Led color={state === "ready" ? "green" : state === "pending" ? "amber" : state === "" ? "off" : state === "failed" ? "red" : "off"}>
          <span className="sr-only">{state || "not set up"}</span>
        </Led>
        <span>
          {state === "pending" ? "Syltech is setting up the hotspot on this router…"
            : state === "" ? "Syltech sets up the hotspot by itself as soon as this router is online."
              : r.hotspot_note}
        </span>
      </p>
      {err && <div className="mt-2"><Alert>{err}</Alert></div>}
      {canEdit && (state === "skipped" || state === "failed") && r.status === "online" && (
        <Button variant="secondary" className="mt-3 h-9" loading={busy} onClick={retry}>Try again</Button>
      )}
    </div>
  );
}


/** The PPPoE server home customers' modems dial into: added by Syltech the first time a PPPoE router is online
 * (or the router's own one is used), with "Set up PPPoE" when it was skipped or failed. */
function PppoeStatus({ r, canEdit, onChange }: { r: RouterDetail; canEdit: boolean; onChange: (next: RouterDetail) => void }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  if (r.mode === "hotspot") return null;
  const state = r.pppoe_state ?? "";
  async function retry() {
    setBusy(true); setErr("");
    try { onChange(await api<RouterDetail>(`/routers/${r.id}/pppoe`, { method: "POST" })); }
    catch (e) { setErr(e instanceof ApiError ? e.message : "Couldn't start the PPPoE setup."); } finally { setBusy(false); }
  }
  return (
    <div className="mt-4 border-t border-line pt-4" data-tour="router-pppoe">
      <p className="text-sm font-medium text-ink">PPPoE for home customers</p>
      <p className="mt-1 flex items-start gap-2 text-sm text-ink-2">
        <Led color={state === "ready" || state === "existing" ? "green" : state === "pending" ? "amber" : state === "failed" ? "red" : "off"}>
          <span className="sr-only">{state || "not set up"}</span>
        </Led>
        <span>
          {state === "pending" ? "Syltech is setting up PPPoE on this router…"
            : state === "" ? "Syltech sets up PPPoE by itself as soon as this router is online: an address pool, a PPPoE server on its LAN, and internet sharing."
              : r.pppoe_note}
        </span>
      </p>
      {err && <div className="mt-2"><Alert>{err}</Alert></div>}
      {canEdit && state !== "pending" && state !== "ready" && state !== "existing" && r.status === "online" && (
        <Button variant="secondary" className="mt-3 h-9" loading={busy} onClick={retry}>{state ? "Try again" : "Set up PPPoE"}</Button>
      )}
    </div>
  );
}
