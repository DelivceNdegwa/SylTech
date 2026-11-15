import { ThemeToggle } from "@/components/theme-toggle";

export default function AuthLayout({ children }: { children: React.ReactNode }) {
  return (
    <main className="relative min-h-dvh">
      <ThemeToggle className="absolute right-4 top-4 z-10 rounded-md sm:right-6 sm:top-6" />
      {children}
    </main>
  );
}
