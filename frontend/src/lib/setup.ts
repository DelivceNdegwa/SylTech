/** The steps an ISP takes to get customers online (GET /isp/setup, or /platform/isps/{id}/setup for staff). */
import type { Mood } from "@/components/guide/mascot";

export type SetupCheck = { key: string; label: string; done: boolean };
export type SetupStage = { key: StageKey; title: string; done: boolean; checks: SetupCheck[] };
export type SetupRouter = { id: string; name: string; status: string; mode: string; hotspot_state: string };
export type SetupProgress = {
  stages: SetupStage[];
  current: StageKey | null;
  done: number;
  total: number;
  complete: boolean;
  routers: SetupRouter[];
  listing: { key: string; ok: boolean; label: string; href?: string }[];
};
export type StageKey = "business" | "router" | "payments" | "packages" | "live";

/** What each step means, for the ISP ("you") and for Syltech staff setting an ISP up ("they"). */
export const STAGE_COPY: Record<StageKey, {
  mood: Mood; you: string; staff: string; href: string; action: string; cheerYou: string; cheerStaff: string;
}> = {
  business: {
    mood: "wave", href: "/settings", action: "Check your business details",
    you: "Your Syltech workspace is ready. That's the first step done.",
    staff: "The workspace exists. The owner joins from the invitation link (you can carry on meanwhile).",
    cheerYou: "You're in! Your business is on Syltech.", cheerStaff: "Business added. Now let's get their router talking to Syltech.",
  },
  router: {
    mood: "point", href: "/routers/new", action: "Add your router",
    you: "Add your MikroTik, paste one script into its terminal and Syltech sets up the rest: the tunnel, the hotspot and the Wi-Fi.",
    staff: "Add their MikroTik and paste the one script in its terminal (or send it to them). Syltech sets up the hotspot by itself once it connects.",
    cheerYou: "Your router is talking to Syltech!", cheerStaff: "Their router is connected. Next: how customers pay.",
  },
  payments: {
    mood: "think", href: "/settings/payments", action: "Connect M-Pesa",
    you: "Connect your paybill or till so customers can pay for packages from their phones. Money goes straight to you.",
    staff: "Connect their paybill or till (M-Pesa prompt, menu payments or both). Keys are encrypted and never shown again.",
    cheerYou: "Payments connected. Money will come straight to you.", cheerStaff: "Payments connected. Now something to sell.",
  },
  packages: {
    mood: "point", href: "/packages", action: "Create a package",
    you: "Create what customers buy: an hour, a day, a month. Pick a speed and a price.",
    staff: "Create their first packages: speed, price and how long each lasts. They can change these any time.",
    cheerYou: "Packages ready. Customers have something to buy!", cheerStaff: "Packages ready. One last look before going live.",
  },
  live: {
    mood: "cheer", href: "/settings/qr", action: "Share your hotspot page",
    you: "Customers find you on Syltech's map and buy on your hotspot page. Share its QR code at your shop.",
    staff: "Check they show on Syltech's map, then share their hotspot page and QR code with them.",
    cheerYou: "You're live! Customers can find you and pay.", cheerStaff: "They're live. Customers can find them and pay.",
  },
};

export const remainingText = (p: SetupProgress) => {
  const left = p.total - p.done;
  return left === 0 ? "All done" : `${left} more step${left === 1 ? "" : "s"} to go`;
};
