import type { Metadata } from "next";

export const metadata: Metadata = { title: "Test bench", robots: { index: false, follow: false } };

/** Development-only stand-ins for the router and the phone. The API behind them exists only with DEBUG on. */
export default function DevLayout({ children }: { children: React.ReactNode }) {
  return (
    <main className="min-h-dvh">
      <div className="mx-auto max-w-2xl px-4 py-10">
        <p className="label-mono">Development only · nothing here touches a real router or M-Pesa</p>
        {children}
      </div>
    </main>
  );
}
