/** Calls to the development-only API (/api/v1/dev). It answers 404 unless the server runs with DEBUG on. */
export async function dev<T>(path: string, body?: unknown): Promise<T> {
  const r = await fetch(`/api/v1/dev/${path}`, body === undefined ? { cache: "no-store" } : {
    method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body),
  });
  if (r.status === 404) throw new Error("The test bench is only available on a development server.");
  if (!r.ok) throw new Error((await r.json().catch(() => null))?.detail ?? `Request failed (${r.status})`);
  return r.json() as Promise<T>;
}

export function randomMac(): string {
  const b = Array.from(crypto.getRandomValues(new Uint8Array(6)));
  b[0] = (b[0] & 0xfc) | 0x02; // locally administered, unicast: never a real vendor's address
  return b.map((x) => x.toString(16).padStart(2, "0").toUpperCase()).join(":");
}
