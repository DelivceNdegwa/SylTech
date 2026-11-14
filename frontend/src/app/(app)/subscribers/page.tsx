"use client";

import { Users } from "lucide-react";

import { Button, EmptyState, PageHeader } from "@/components/ui";

export default function SubscribersPage() {
  return (
    <>
      <PageHeader title="Subscribers" description="Everyone who buys internet from you, on PPPoE or hotspot." />
      <EmptyState
        icon={<Users size={22} />}
        title="No subscribers yet"
        body="Connect a router first, then add subscribers and assign each one a package."
        action={<Button disabled>Add a subscriber (coming soon)</Button>}
      />
    </>
  );
}
