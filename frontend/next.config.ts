import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  // Plain files (HTML, JS, CSS) served by Caddy, later embedded in the Go binary. No Node server in
  // production. The sign-in gate, dynamic-route shells and /dev 404 live in frontend/Caddyfile.
  output: "export",
  // Development only: let a phone on the same Wi-Fi load the dev server through http://<laptop IP>:8088.
  allowedDevOrigins: ["192.168.1.63"],
};

export default nextConfig;
