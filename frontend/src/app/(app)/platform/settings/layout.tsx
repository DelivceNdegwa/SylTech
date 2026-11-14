import { SettingsTabs } from "@/components/settings-tabs";

export default function PlatformSettingsLayout({ children }: { children: React.ReactNode }) {
  return (
    <div className="max-w-5xl">
      <SettingsTabs title="Settings" tabs={[
        { href: "/platform/settings", label: "General" },
        { href: "/platform/settings/security", label: "Security" },
        { href: "/platform/settings/advanced", label: "Advanced" },
      ]} />
      {children}
    </div>
  );
}
