"use client";

import { ActivityLog } from "@/components/activity-log";
import { PageHeader } from "@/components/ui";

/** Platform → Activity: everything done on Syltech, by ISPs and by Syltech's team (super admins). */
export default function PlatformActivityPage() {
  return (
    <div className="flex flex-col gap-4">
      <PageHeader title="Activity" description="Everything done on Syltech, by ISPs and by the Syltech team, newest first. Nobody can edit it." />
      <div data-tour="p-activity"><ActivityLog endpoint="/platform/activity" platform /></div>
    </div>
  );
}
