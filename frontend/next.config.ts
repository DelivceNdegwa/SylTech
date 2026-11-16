import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  output: "standalone",
  poweredByHeader: false,
  // Development only: let a phone on the same Wi-Fi load the dev server through http://<laptop IP>:8088.
  allowedDevOrigins: ["192.168.1.63"],
};

export default nextConfig;
