import type { ReactNode } from "react";

// Static export: one shell page per dynamic route ("_"); Caddy serves it for every slug (see frontend/Caddyfile).
export function generateStaticParams() {
  return [{ slug: "_" }];
}

export default function Layout({ children }: { children: ReactNode }) {
  return children;
}
