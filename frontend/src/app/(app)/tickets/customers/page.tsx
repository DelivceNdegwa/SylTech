"use client";

import { CustomerTickets } from "@/components/customer-tickets";
import { PageHeader } from "@/components/ui";

export default function CustomerTicketsPage() {
  return (
    <div className="flex flex-col gap-5">
      <PageHeader title="Customer tickets" description="Problems customers report, from the first call to fixed. Log every one so nothing is forgotten." />
      <CustomerTickets />
    </div>
  );
}
