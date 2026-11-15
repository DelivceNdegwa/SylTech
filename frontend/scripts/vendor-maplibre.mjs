// Copies MapLibre's web worker into public/ so the browser can load it from a stable URL.
// Bundlers (Turbopack) don't place it next to the main chunk, where MapLibre looks by default.
import { copyFileSync, mkdirSync, readFileSync } from "node:fs";

const { version } = JSON.parse(readFileSync("node_modules/maplibre-gl/package.json", "utf8"));
mkdirSync("public/vendor", { recursive: true });
copyFileSync("node_modules/maplibre-gl/dist/maplibre-gl-worker.mjs", `public/vendor/maplibre-gl-worker-${version}.mjs`);
