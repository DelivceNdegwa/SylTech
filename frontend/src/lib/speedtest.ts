/** The speed test that runs on the device, against Cloudflare's nearest server (what fast.com does with Netflix's):
 * many parallel downloads, then uploads, measured every second. The burst peak is the best second in the opening
 * seconds, where a MikroTik burst shows; sustained is the steady speed after the burst has run out. */

export type Plan = { down_kbps: number | null; up_kbps: number | null; burst_down_kbps: number | null; burst_up_kbps: number | null; burst_seconds: number | null };
export type Measured = {
  down_kbps: number; up_kbps: number; peak_down_kbps: number; peak_up_kbps: number;
  latency_ms: number; jitter_ms: number; server: string; down_samples: number[]; up_samples: number[];
};
export type Progress = { phase: "latency" | "download" | "upload" | "done"; kbps: number; fraction: number; samples: number[];
  latency_ms?: number | null; down_kbps?: number };
export type SpeedTestOut = {
  id: number; target: "customer" | "package"; kind: string; login: string; status: string; router: string;
  subscriber: { id: string; name: string } | null; package: { id: string; name: string } | null;
  plan: Plan; down_kbps: number | null; up_kbps: number | null; peak_down_kbps: number | null; peak_up_kbps: number | null;
  latency_ms: number | null; jitter_ms: number | null; server: string; router_peak_down_kbps: number | null;
  router_down_kbps: number | null; router_check: string; created_at: string; finished_at: string | null;
  samples: { down?: number[]; up?: number[]; router_down?: number[] };
  /** on: is this device on the ISP's network (same internet address as a router)? null = can't tell */
  network?: { device_ip: string; on: boolean | null } | null;
  password?: string; valid_minutes?: number | null;
};

const CF = "https://speed.cloudflare.com";
const now = () => performance.now();

async function latency(): Promise<{ ms: number; jitter: number }> {
  const times: number[] = [];
  for (let i = 0; i < 10; i++) {
    const t = now();
    try { await fetch(`${CF}/__down?bytes=0&r=${Math.random()}`, { cache: "no-store" }); } catch { continue; }
    times.push(now() - t);
  }
  if (!times.length) throw new Error("Couldn't reach the test server. Check that this device is online.");
  const warm = times.slice(1).length ? times.slice(1) : times; // the first one includes connecting
  const sorted = [...warm].sort((a, b) => a - b);
  const jitter = warm.length > 1 ? warm.slice(1).reduce((a, x, i) => a + Math.abs(x - warm[i]), 0) / (warm.length - 1) : 0;
  return { ms: Math.round(sorted[Math.floor(sorted.length / 2)]), jitter: Math.round(jitter) };
}

/** Run `worker` on `streams` connections for `seconds`, counting bytes; returns kbps for each whole second. */
async function measure(seconds: number, streams: number, worker: (count: (n: number) => void, signal: AbortSignal) => Promise<void>,
  onSecond: (kbps: number, i: number, series: number[]) => void): Promise<number[]> {
  const ctl = new AbortController();
  let total = 0;
  const count = (n: number) => { total += n; };
  const loops = Array.from({ length: streams }, async () => {
    while (!ctl.signal.aborted) {
      try { await worker(count, ctl.signal); } catch { if (!ctl.signal.aborted) await new Promise((r) => setTimeout(r, 200)); }
    }
  });
  const series: number[] = [];
  let last = 0;
  let lastAt = now();
  for (let i = 0; i < seconds; i++) {
    await new Promise((r) => setTimeout(r, 1000));
    // by the real time passed: a busy page fires the timer late, and counting that as one second inflates it
    const t = now();
    const kbps = Math.round(((total - last) * 8) / Math.max(1, t - lastAt));
    last = total;
    lastAt = t;
    series.push(kbps);
    onSecond(kbps, i, series);
  }
  ctl.abort();
  await Promise.allSettled(loops);
  return series;
}

async function downWorker(count: (n: number) => void, signal: AbortSignal) {
  const res = await fetch(`${CF}/__down?bytes=50000000&r=${Math.random()}`, { cache: "no-store", signal });
  const reader = res.body!.getReader();
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return;
    count(value.byteLength);
  }
}

/* Upload: progress events over HTTP/2 come in jumps (all at once into the buffer, then nothing), so each chunk is
   counted when the server has it. Chunks start small, so slow lines still give a reading every second, and grow
   on fast lines so request overhead doesn't cap the result. */
const MAX_CHUNK = 1_000_000; // big chunks taken during a burst stall for seconds once the line drops to its plan
const BUF = new Uint8Array(MAX_CHUNK);
function upWorker(count: (n: number) => void, signal: AbortSignal, state: { size: number }) {
  return new Promise<void>((resolve, reject) => {
    const x = new XMLHttpRequest();
    const size = state.size;
    const t = now();
    x.onload = () => {
      count(size);
      const took = now() - t;
      if (took < 300 && state.size < MAX_CHUNK) state.size = Math.min(MAX_CHUNK, state.size * 2);
      else if (took > 800 && state.size > 64_000) state.size = Math.max(64_000, Math.floor(state.size / 2));
      resolve();
    };
    x.onerror = () => reject(new Error("upload"));
    x.onabort = () => resolve();
    signal.addEventListener("abort", () => x.abort());
    x.open("POST", `${CF}/__up?r=${Math.random()}`);
    x.send(BUF.subarray(0, size));
  });
}

/** Burst peak (best second in the opening part) and sustained (average of the steady part after the burst). */
export function split(series: number[], burstSeconds: number | null): { peak: number; sustained: number } {
  if (!series.length) return { peak: 0, sustained: 0 };
  const opening = series.slice(0, Math.max(4, (burstSeconds ?? 0) + 3));
  const steady = series.slice(Math.max(2, (burstSeconds ?? 0) + 1));
  const s = steady.length >= 3 ? steady : series.slice(1);
  // the average over the steady part: uploads arrive in chunks, so single seconds can read 0 on a slow line
  return { peak: Math.max(...opening), sustained: s.length ? Math.round(s.reduce((a, x) => a + x, 0) / s.length) : 0 };
}

export async function runSpeedTest(plan: Plan | null, onProgress: (p: Progress) => void): Promise<Measured> {
  const burst = plan?.burst_seconds ?? null;
  const downFor = Math.min(22, Math.max(12, (burst ?? 0) + 10));
  const upFor = Math.min(16, Math.max(9, (burst ?? 0) + 6));
  let server = "";
  fetch(`${CF}/meta`).then((r) => r.json()).then((m: { city?: string; colo?: string | { iata?: string; city?: string } }) => {
    const code = typeof m.colo === "string" ? m.colo : m.colo?.iata;
    const city = (typeof m.colo === "object" && m.colo?.city) || m.city;
    server = [city, code && `(${code})`].filter(Boolean).join(" ");
  }).catch(() => {});
  onProgress({ phase: "latency", kbps: 0, fraction: 0, samples: [] });
  const lat = await latency();
  const down = await measure(downFor, 6, downWorker, (kbps, i, s) => onProgress({ phase: "download", kbps, fraction: (i + 1) / downFor, samples: [...s], latency_ms: lat.ms }));
  const downDone = split(down, burst).sustained;
  const chunk = { size: 256_000 };
  const up = await measure(upFor, 4, (c, sig) => upWorker(c, sig, chunk), (kbps, i, s) => onProgress({ phase: "upload", kbps, fraction: (i + 1) / upFor, samples: [...s], latency_ms: lat.ms, down_kbps: downDone }));
  onProgress({ phase: "done", kbps: 0, fraction: 1, samples: [] });
  const d = split(down, burst), u = split(up, burst);
  if (!d.peak) throw new Error("The download didn't start. Check that this device is online, then try again.");
  return { down_kbps: d.sustained, up_kbps: u.sustained, peak_down_kbps: d.peak, peak_up_kbps: u.peak,
    latency_ms: lat.ms, jitter_ms: lat.jitter, server: server.slice(0, 60), down_samples: down, up_samples: up };
}

export const mbps = (kbps: number | null | undefined) => kbps == null ? "—" : kbps >= 1000 ? `${(kbps / 1000).toFixed(kbps >= 100_000 ? 0 : 1)} Mbps` : `${kbps} kbps`;

/** Plain words on how the result compares with the package. */
export function verdict(t: { plan: Plan; down_kbps: number | null; peak_down_kbps: number | null; network?: SpeedTestOut["network"];
  router_peak_down_kbps?: number | null }) {
  const plan = t.plan.down_kbps, got = t.down_kbps ?? 0;
  const out: { tone: "green" | "amber" | "red"; text: string }[] = [];
  if (t.network?.on === false) return out; // another connection's internet: nothing to say about the package
  // the router saw far less on this login than the device got: the device wasn't on it, so the router line says it all
  if (t.router_peak_down_kbps != null && t.peak_down_kbps && t.router_peak_down_kbps < t.peak_down_kbps * 0.3) return out;
  if (plan) {
    const r = got / plan;
    out.push(r > 1.3 ? { tone: "amber", text: `Faster than the package (${mbps(got)} on a ${mbps(plan)} plan): the router may not be limiting this login, or this device isn't on it.` }
      : r >= 0.85 ? { tone: "green", text: `Getting the package's speed: ${mbps(got)} steady on a ${mbps(plan)} plan.` }
        : r >= 0.6 ? { tone: "amber", text: `A bit below the package: ${mbps(got)} steady on a ${mbps(plan)} plan.` }
          : { tone: "red", text: `Well below the package: ${mbps(got)} steady on a ${mbps(plan)} plan. Check the signal, the link to the router, or the router's own internet.` });
  }
  const burst = t.plan.burst_down_kbps;
  if (burst && t.peak_down_kbps != null) {
    out.push(t.peak_down_kbps >= burst * 0.8
      ? { tone: "green", text: `Burst works: ${mbps(t.peak_down_kbps)} at the start, for a ${mbps(burst)} burst.` }
      : { tone: "amber", text: `The burst wasn't reached: ${mbps(t.peak_down_kbps)} at the start, for a ${mbps(burst)} burst. The connection may be the limit, or the burst isn't on the router.` });
  }
  return out;
}
