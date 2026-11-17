"use client";

import { PaymentSettings } from "@/components/payment-settings";
import { SafaricomUrls } from "@/components/safaricom-urls";
import { SectionIntro } from "@/components/ui";
import { useSession } from "@/lib/session";

export default function IspPaymentSettingsPage() {
  const { isp } = useSession();
  if (!isp) return null;
  return (
    <>
      <SectionIntro title="Customer payments" body="Choose how customers pay you (M-Pesa direct or Kopo Kopo) and connect it. Customers then pay for packages from their phones." />
      <div data-tour="mpesa"><PaymentSettings base="/isp/payments" who="isp" canEdit={["owner", "admin"].includes(isp.role)} /></div>
      <SafaricomUrls />
    </>
  );
}
