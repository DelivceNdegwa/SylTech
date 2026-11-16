import { Suspense } from "react";

import { JoinForm } from "@/components/join-form";

export default function PlatformJoinPage() {
  return <Suspense><JoinForm scope="platform" /></Suspense>;
}
