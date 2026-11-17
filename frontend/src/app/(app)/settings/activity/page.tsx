"use client";

import { ActivityLog } from "@/components/activity-log";

/** Settings → Activity: who on the team did what (owner and admins). */
export default function ActivityPage() {
  return (
    <div className="flex flex-col gap-4">
      <p className="text-sm text-ink-2">Everything your team did in Syltech, newest first: routers added, packages changed, customers moved, passwords viewed, sign-ins. Kept for your records; nobody can edit it.</p>
      <div data-tour="activity"><ActivityLog endpoint="/isp/activity" download="activity" /></div>
    </div>
  );
}
