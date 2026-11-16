import { SettingsTabs } from "@/components/settings-tabs";

export default function IspSettingsLayout({ children }: { children: React.ReactNode }) {
  return (
    <div className="max-w-5xl">
      <SettingsTabs title="Settings" tabs={[
        { href: "/settings", label: "General" },
        { href: "/settings/payments", label: "Payments" },
        { href: "/settings/sms", label: "SMS" },
        { href: "/settings/billing", label: "Billing" },
      ]} />
      {children}
    </div>
  );
}
