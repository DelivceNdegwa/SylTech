import type { ReactNode } from "react";

// Static export: one shell page per dynamic route ("_"); Caddy serves it for every id (see frontend/Caddyfile).
export function generateStaticParams() {
  return [{ id: "_" }];
}

export default function Layout({ children }: { children: ReactNode }) {
  return children;
}
