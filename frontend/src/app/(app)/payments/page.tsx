"use client";

import { CreditCard } from "lucide-react";

import { Button, EmptyState, PageHeader } from "@/components/ui";

export default function PaymentsPage() {
  return (
    <>
      <PageHeader title="Payments" description="M-Pesa payments from your subscribers, matched to their accounts." />
      <EmptyState
        icon={<CreditCard size={22} />}
        title="No payments yet"
        body="Connect your Paybill or Till number and payments will appear here as they arrive."
        action={<Button disabled>Connect M-Pesa (coming soon)</Button>}
      />
    </>
  );
}
