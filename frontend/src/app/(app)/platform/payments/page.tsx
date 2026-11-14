"use client";

import { MpesaSetup } from "@/components/mpesa-setup";
import { PageHeader } from "@/components/ui";

export default function PlatformPaymentSettingsPage() {
  return (
    <div className="max-w-5xl">
      <PageHeader title="Payment settings" description="Syltech's own M-Pesa account. ISPs pay their monthly Syltech bill into it." />
      <MpesaSetup base="/platform/payments" who="platform" canEdit />
    </div>
  );
}
