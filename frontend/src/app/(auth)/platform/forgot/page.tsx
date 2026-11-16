import { Suspense } from "react";

import { ForgotForm } from "@/components/password-reset";

export default function Page() {
  return <Suspense><ForgotForm scope="platform" /></Suspense>;
}
