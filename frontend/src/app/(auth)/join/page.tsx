import { Suspense } from "react";

import { JoinForm } from "@/components/join-form";

export default function JoinPage() {
  return <Suspense><JoinForm scope="isp" /></Suspense>;
}
