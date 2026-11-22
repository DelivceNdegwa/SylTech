"use client";

import type { ReactNode } from "react";

import { useSignupOpen } from "@/lib/signup";

/** Shows its children only while the public ISP sign-up is open (Platform → Site content → ISP sign-up). */
export function IfSignup({ children, otherwise = null }: { children: ReactNode; otherwise?: ReactNode }) {
  return <>{useSignupOpen() ? children : otherwise}</>;
}
