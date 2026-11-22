"use client";

import { SettingsTabs } from "@/components/settings-tabs";
import { useSession } from "@/lib/session";

const TABS = [
  { href: "/settings", label: "General", section: null },
  { href: "/settings/team", label: "Team", section: "team" },
  { href: "/settings/notifications", label: "Notifications", section: "notify_settings" },
  { href: "/settings/payments", label: "Payments", section: "payment_settings" },
  { href: "/settings/qr", label: "QR codes", section: null },
  { href: "/settings/sms", label: "SMS", section: "sms" },
  { href: "/settings/billing", label: "Billing", section: "billing" },
  { href: "/settings/activity", label: "Activity", section: "activity" },
];

export default function IspSettingsLayout({ children }: { children: React.ReactNode }) {
  const { isp } = useSession();
  const access = isp?.access ?? {};
  return (
    <div className="max-w-5xl">
      <SettingsTabs title="Settings" tabs={TABS.filter((t) => !t.section || t.section in access)} />
      {children}
    </div>
  );
}
