"use client";

import { PaymentSettings } from "@/components/payment-settings";
import { SectionIntro } from "@/components/ui";

export default function PlatformPaymentSettingsPage() {
  return (
    <>
      <SectionIntro title="Payment account" body="Syltech's own payment account. ISPs pay their monthly Syltech bill into it." />
      <PaymentSettings base="/platform/payments" who="platform" canEdit />
    </>
  );
}
