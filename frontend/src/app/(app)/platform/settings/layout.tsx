"use client";

import { SettingsTabs } from "@/components/settings-tabs";
import { useSession } from "@/lib/session";

const TABS = [
  { href: "/platform/settings", label: "Payment account", section: "payments" },
  { href: "/platform/settings/security", label: "Security", section: "security" },
  { href: "/platform/settings/router-setup", label: "Router setup", section: "router_setup" },
  { href: "/platform/settings/advanced", label: "Advanced", section: "security" },
];

export default function PlatformSettingsLayout({ children }: { children: React.ReactNode }) {
  const { user } = useSession();
  const access = user.platform_access ?? {};
  return (
    <div className="max-w-5xl">
      <SettingsTabs title="Settings" tabs={TABS.filter((t) => t.section in access)} />
      {children}
    </div>
  );
}
