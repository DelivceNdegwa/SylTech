import { Suspense } from "react";

import { ResetForm } from "@/components/password-reset";

export default function Page() {
  return <Suspense><ResetForm scope="platform" /></Suspense>;
}
