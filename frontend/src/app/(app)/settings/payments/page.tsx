"use client";

import Link from "next/link";
import { ArrowLeft } from "lucide-react";

import { MpesaSetup } from "@/components/mpesa-setup";
import { PageHeader } from "@/components/ui";
import { useSession } from "@/lib/session";

export default function IspPaymentSettingsPage() {
  const { isp } = useSession();
  if (!isp) return null;
  return (
    <div className="max-w-5xl">
      <Link href="/settings" className="mb-6 inline-flex items-center gap-1.5 text-sm text-ink-2 hover:text-white">
        <ArrowLeft size={15} /> Settings
      </Link>
      <PageHeader title="M-Pesa" description="Connect your paybill or till so customers can pay for packages from their phones." />
      <MpesaSetup base="/isp/payments" who="isp" canEdit={["owner", "admin"].includes(isp.role)} />
    </div>
  );
}
