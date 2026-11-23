"use client";

import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";

import { Alert, Button, cx } from "@/components/ui";
import { api, ApiError } from "@/lib/api";

type ScriptVersion = "auto" | "7" | "6";

/** The setup script. Default: one paste for any RouterOS (it detects 6 or 7 and downloads the matching setup).
 * "Paste it all instead" gives the full script for a chosen version, for routers that can't download (no DNS,
 * very old RouterOS 6). */
export function ScriptBox({ routerId, onCopied }: { routerId: string; onCopied?: () => void }) {
  const [version, setVersion] = useState<ScriptVersion>("auto");
  const [script, setScript] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [err, setErr] = useState("");
  useEffect(() => {
    setScript(null);
    api<{ script: string }>(`/routers/${routerId}/setup-script?version=${version}`)
      .then((d) => setScript(d.script))
      .catch((e) => setErr(e instanceof ApiError ? e.message : "Couldn't load the script."));
  }, [routerId, version]);

  async function copy() {
    if (!script) return;
    await navigator.clipboard.writeText(script);
    setCopied(true);
    onCopied?.();
    setTimeout(() => setCopied(false), 2500);
  }

  if (err) return <Alert>{err}</Alert>;
  return (
    <div className="flex flex-col gap-2">
      <div className="overflow-hidden rounded-[6px] border border-line-strong bg-page">
        <div className="flex items-center justify-between gap-3 border-b border-line px-3 py-2">
          <span className="font-mono text-[0.68rem] text-muted">
            {version === "auto" ? "WORKS ON ROUTEROS 6 AND 7" : `ROUTEROS ${version} SCRIPT`}
          </span>
          <Button variant={copied ? "secondary" : "primary"} className="h-8 px-3 text-sm" onClick={copy} disabled={!script}>
            {copied ? <><Check size={15} /> Copied</> : <><Copy size={15} /> Copy script</>}
          </Button>
        </div>
        <pre className="max-h-56 overflow-auto whitespace-pre-wrap break-all px-3 py-3 font-mono text-[0.72rem] leading-relaxed text-ink-2">{script ?? "Loading…"}</pre>
      </div>
      {version === "auto" ? (
        <p className="text-xs text-muted">
          It checks your RouterOS version and sets up the right tunnel by itself. Router can&rsquo;t download it (no DNS, very old RouterOS)?{" "}
          <button type="button" className="underline underline-offset-2 hover:text-ink" onClick={() => setVersion("7")}>Paste the full script instead</button>.
        </p>
      ) : (
        <div className="flex flex-wrap items-center gap-2 text-xs text-muted">
          <span>Full script for</span>
          {(["7", "6"] as const).map((v) => (
            <button key={v} type="button" aria-pressed={version === v} onClick={() => setVersion(v)}
              className={cx("rounded-md border px-2 py-0.5", version === v ? "border-ink text-ink" : "border-line-strong hover:text-ink")}>RouterOS {v}</button>
          ))}
          <span>· your version is at the bottom of WinBox.</span>
          <button type="button" className="underline underline-offset-2 hover:text-ink" onClick={() => setVersion("auto")}>Back to the one-paste script</button>
        </div>
      )}
    </div>
  );
}
