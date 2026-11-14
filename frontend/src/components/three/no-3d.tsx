"use client";

/** Shown in place of a 3D scene when the device can't run WebGL. */
export function No3D({ className, label }: { className?: string; label: string }) {
  return (
    <div className={className} role="img" aria-label={label}>
      <div className="grid h-full w-full place-items-center p-6 text-center">
        <p className="max-w-xs text-sm text-muted">
          The 3D view needs hardware acceleration, which is off on this device. Everything else works normally.
        </p>
      </div>
    </div>
  );
}
