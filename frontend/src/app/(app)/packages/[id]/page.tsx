"use client";


import { PackageForm } from "@/components/package-form";
import { Alert, Spinner } from "@/components/ui";
import { api, ApiError } from "@/lib/api";
import type { Package } from "@/lib/packages";
import { usePoll } from "@/lib/routers";
import { usePathParam } from "@/lib/route-param";

export default function EditPackagePage() {
  const id = usePathParam("/packages/");
  const { data, error } = usePoll(() => api<Package>(`/packages/${id}`), 600000, [id], `package:${id}`);
  if (error instanceof ApiError) return <Alert>{error.message}</Alert>;
  if (!data) return <Spinner label="Loading package" />;
  return <PackageForm key={data.id} initial={data} kind={data.kind} />;
}
