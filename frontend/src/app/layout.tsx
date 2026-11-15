import type { Metadata } from "next";
import { Big_Shoulders_Stencil, Instrument_Sans, JetBrains_Mono } from "next/font/google";
import "./globals.css";

const instrument = Instrument_Sans({ variable: "--font-instrument", subsets: ["latin"], weight: ["400", "500", "600", "700"] });
// Public site display face: estate-gate stencil lettering (DESIGN.md)
const stencil = Big_Shoulders_Stencil({ variable: "--font-stencil", subsets: ["latin"], weight: ["700", "800", "900"], display: "swap" });
const jetbrains = JetBrains_Mono({ variable: "--font-jetbrains", subsets: ["latin"], weight: ["400", "500"] });

export const metadata: Metadata = {
  title: { default: "Syltech Telecom", template: "%s · Syltech Telecom" },
  description: "Run your ISP: routers, subscribers and M-Pesa payments in one place.",
};

export default function RootLayout({ children }: Readonly<{ children: React.ReactNode }>) {
  return (
    <html lang="en">
      <body className={`${instrument.variable} ${stencil.variable} ${jetbrains.variable} antialiased`}>{children}</body>
    </html>
  );
}
