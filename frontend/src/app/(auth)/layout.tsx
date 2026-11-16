import { ThemePicker } from "@/components/theme-toggle";

export default function AuthLayout({ children }: { children: React.ReactNode }) {
  return (
    <main className="relative min-h-dvh">
      <ThemePicker className="absolute right-4 top-4 z-10 sm:right-6 sm:top-6" />
      {children}
    </main>
  );
}
