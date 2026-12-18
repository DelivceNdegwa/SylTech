"use client";

import dynamic from "next/dynamic";

export * from "./shared";

// three.js is about 600 KB: it downloads only when a page actually shows a scene, after the page itself is
// usable. Until then the scene's box stays empty (it sits on the page's own background).
const blank = () => <div aria-hidden className="absolute inset-0" />;

export const RouterScene = dynamic(() => import("./router-scene").then((m) => m.RouterScene), { ssr: false, loading: blank });
export const FleetScene = dynamic(() => import("./fleet-scene").then((m) => m.FleetScene), { ssr: false, loading: blank });
