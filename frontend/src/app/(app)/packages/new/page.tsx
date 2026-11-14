"use client";

import { use } from "react";

import { PackageForm } from "@/components/package-form";

export default function NewPackagePage({ searchParams }: { searchParams: Promise<{ kind?: string }> }) {
  const { kind } = use(searchParams);
  return <PackageForm kind={kind === "pppoe" ? "pppoe" : "hotspot"} />;
}
