"use client";

import { useEffect, useRef, useState } from "react";
import * as THREE from "three";

import type { RouterStatus } from "@/lib/routers";

import { No3D } from "./no-3d";

import { addFloor, addStudioLights, Bin, buildRouterModel, C, fitCamera, mountRenderer, prefersReducedMotion, STATUS_HEX } from "./router-model";

export type FleetUnit = {
  id: string;
  name: string;
  status: RouterStatus;
  clients: number;
  errorsDelta: number;
};

const MAX_UNITS = 48;

/** Health in one word, used for colour and ordering. Problems first so they're never off-screen. */
export function unitHealth(u: FleetUnit): "problem" | "warning" | "ok" | "idle" {
  if (u.status === "offline" || u.status === "error") return "problem";
  if (u.status === "connecting" || (u.status === "online" && u.errorsDelta > 0)) return "warning";
  if (u.status === "online") return "ok";
  return "idle";
}
const ORDER = { problem: 0, warning: 1, ok: 2, idle: 3 };

/**
 * Every router at a glance: one small unit per router on a shared floor.
 *  - status LED on each unit, plus a floor ring: red pulse = problem, amber = verifying / new errors,
 *    none = healthy, dimmed unit = waiting for setup
 *  - a light column above each unit whose height follows its client count
 *  - hover lifts a unit; click opens it
 */
export function FleetScene({
  units,
  hoveredId,
  onHover,
  onSelect,
  className,
  label,
  distance = 1,
}: {
  units: FleetUnit[];
  hoveredId?: string | null;
  onHover?: (id: string | null) => void;
  onSelect?: (id: string) => void;
  className?: string;
  label: string;
  /** Pull the camera back (>1) for narrow panels such as the landing page hero. */
  distance?: number;
}) {
  const mountRef = useRef<HTMLDivElement>(null);
  const [no3d, setNo3d] = useState(false);
  const live = useRef({ units, hoveredId, onHover, onSelect });
  live.current = { units, hoveredId, onHover, onSelect };
  const layoutKey = units
    .slice(0, MAX_UNITS)
    .map((u) => u.id)
    .join(",");

  useEffect(() => {
    const mount = mountRef.current;
    if (!mount) return;
    const reduced = prefersReducedMotion();
    const bin = new Bin();
    const mounted = mountRenderer(mount);
    if (!mounted) {
      setNo3d(true);
      return;
    }
    const { renderer, el } = mounted;
    const scene = new THREE.Scene();
    const camera = new THREE.PerspectiveCamera(32, 1, 0.1, 400);
    addStudioLights(scene);

    const list = [...live.current.units].sort((a, b) => ORDER[unitHealth(a)] - ORDER[unitHealth(b)]).slice(0, MAX_UNITS);
    const n = Math.max(list.length, 1);
    const cols = Math.min(n, Math.ceil(Math.sqrt(n * 1.8)));
    const rows = Math.ceil(n / cols);
    const SX = 3.4;
    const SZ = 3.0;
    addFloor(scene, bin, 0, Math.max(cols * SX, rows * SZ) + 8);

    type Unit = {
      id: string;
      root: THREE.Group;
      led: THREE.MeshBasicMaterial;
      ring: THREE.Mesh;
      ringMat: THREE.MeshBasicMaterial;
      column: THREE.Mesh;
      columnMat: THREE.MeshBasicMaterial;
      beacon: THREE.Mesh;
      beaconMat: THREE.MeshBasicMaterial;
      halo: THREE.Mesh;
      haloMat: THREE.MeshBasicMaterial;
      body: THREE.Object3D[];
      hit: THREE.Mesh;
      lift: number;
    };
    const unitObjs: Unit[] = [];
    const ringGeo = bin.add(new THREE.RingGeometry(1.25, 1.42, 48));
    const colGeo = bin.add(new THREE.CylinderGeometry(0.09, 0.09, 1, 12));
    colGeo.translate(0, 0.5, 0);
    const hitGeo = bin.add(new THREE.BoxGeometry(2.6, 2.6, 2.2));
    const beaconGeo = bin.add(new THREE.SphereGeometry(0.16, 20, 20));
    const haloGeo = bin.add(new THREE.SphereGeometry(0.34, 20, 20));
    const hitMat = bin.add(new THREE.MeshBasicMaterial({ visible: false }));

    list.forEach((u, i) => {
      const c = i % cols;
      const r = Math.floor(i / cols);
      const root = new THREE.Group();
      root.position.set((c - (cols - 1) / 2) * SX, 0, (r - (rows - 1) / 2) * SZ);
      const model = buildRouterModel(bin, 5, { detail: false });
      model.group.scale.setScalar(0.5);
      model.group.position.y = 0.18;
      root.add(model.group);
      const ringMat = bin.add(new THREE.MeshBasicMaterial({ color: C.red, transparent: true, opacity: 0, side: THREE.DoubleSide, depthWrite: false }));
      const ring = new THREE.Mesh(ringGeo, ringMat);
      ring.rotation.x = -Math.PI / 2;
      ring.position.y = 0.02;
      root.add(ring);
      const columnMat = bin.add(new THREE.MeshBasicMaterial({ color: 0xffffff, transparent: true, opacity: 0.55 }));
      const column = new THREE.Mesh(colGeo, columnMat);
      column.position.set(0, 0.62, -0.2);
      root.add(column);
      const beaconMat = bin.add(new THREE.MeshBasicMaterial({ color: C.off }));
      const beacon = new THREE.Mesh(beaconGeo, beaconMat);
      beacon.position.set(0, 0.85, -0.2);
      root.add(beacon);
      const haloMat = bin.add(new THREE.MeshBasicMaterial({ color: C.off, transparent: true, opacity: 0.18, depthWrite: false }));
      const halo = new THREE.Mesh(haloGeo, haloMat);
      beacon.add(halo);
      const hit = new THREE.Mesh(hitGeo, hitMat);
      hit.position.y = 0.8;
      hit.userData.id = u.id;
      root.add(hit);
      scene.add(root);
      unitObjs.push({ id: u.id, root, led: model.statusLed, ring, ringMat, column, columnMat, beacon, beaconMat, halo, haloMat, body: model.group.children, hit, lift: 0 });
    });

    // Camera frames the whole floor from a 3/4 view.
    const span = Math.max(cols * SX, rows * SZ * 1.3, 6);
    const target = new THREE.Vector3(0, 0.4, 0);
    const place = () => {
      camera.position.set(span * 0.18 * distance, (span * 0.62 + 2.5) * distance, (span * 0.95 + 3) * distance);
      camera.lookAt(target);
    };
    place();

    const ray = new THREE.Raycaster();
    const ndc = new THREE.Vector2();
    let hovered: string | null = null;
    const pick = (e: PointerEvent) => {
      const r = el.getBoundingClientRect();
      ndc.set(((e.clientX - r.left) / r.width) * 2 - 1, -((e.clientY - r.top) / r.height) * 2 + 1);
      ray.setFromCamera(ndc, camera);
      const hit = ray.intersectObjects(unitObjs.map((u) => u.hit), false)[0];
      return hit ? (hit.object.userData.id as string) : null;
    };
    const move = (e: PointerEvent) => {
      const id = pick(e);
      el.style.cursor = id ? "pointer" : "default";
      if (id !== hovered) {
        hovered = id;
        live.current.onHover?.(id);
      }
    };
    const leave = () => {
      hovered = null;
      live.current.onHover?.(null);
    };
    const click = (e: PointerEvent) => {
      const id = pick(e);
      if (id) live.current.onSelect?.(id);
    };
    el.addEventListener("pointermove", move);
    el.addEventListener("pointerleave", leave);
    el.addEventListener("click", click as unknown as EventListener);

    const ro = new ResizeObserver(() => fitCamera(renderer, camera, mount));
    ro.observe(mount);
    fitCamera(renderer, camera, mount);

    let raf = 0;
    const t0 = performance.now();
    let last = t0;
    const loop = (now: number) => {
      const t = (now - t0) / 1000;
      const dt = Math.min((now - last) / 1000, 0.05);
      last = now;
      const byId = new Map(live.current.units.map((u) => [u.id, u]));
      const focus = live.current.hoveredId ?? hovered;
      unitObjs.forEach((o, i) => {
        const u = byId.get(o.id);
        if (!u) return;
        const health = unitHealth(u);
        const blinkOn = reduced || Math.sin(t * 6 + i) > -0.3;
        o.led.color.setHex(u.status === "connecting" && !blinkOn ? C.off : STATUS_HEX[u.status]);
        // floor ring: red pulse for problems, amber for warnings, none when healthy
        if (health === "problem" || health === "warning") {
          o.ringMat.color.setHex(health === "problem" ? C.red : C.amber);
          const pulse = reduced ? 1 : 0.5 + 0.5 * Math.sin(t * (health === "problem" ? 4 : 2) + i);
          o.ringMat.opacity = 0.35 + pulse * 0.55;
          o.ring.scale.setScalar(reduced ? 1 : 1 + pulse * 0.08);
        } else o.ringMat.opacity = focus === o.id ? 0.6 : 0;
        if (health !== "problem" && health !== "warning") o.ringMat.color.setHex(0xffffff);
        // client column (log scale so 5 and 500 clients both read); the beacon rides on top
        const h = u.status === "online" && u.clients > 0 ? Math.log10(1 + u.clients) * 1.1 : 0.001;
        o.column.scale.y += (h - o.column.scale.y) * Math.min(1, dt * 4);
        o.column.visible = o.column.scale.y > 0.01;
        const hex = STATUS_HEX[u.status];
        const beaconOn = u.status !== "connecting" || blinkOn;
        o.beaconMat.color.setHex(beaconOn ? (u.status === "pending" ? 0x555555 : hex) : C.off);
        o.haloMat.color.setHex(u.status === "pending" ? 0x000000 : hex);
        o.haloMat.opacity = u.status === "pending" ? 0 : reduced ? 0.22 : 0.16 + 0.1 * Math.sin(t * (health === "problem" ? 5 : 1.6) + i);
        o.beacon.position.y = 0.62 + o.column.scale.y + 0.22;
        // hover lift; waiting units sit dimmed
        const targetLift = focus === o.id ? 0.35 : 0;
        o.lift += (targetLift - o.lift) * Math.min(1, dt * 8);
        o.root.position.y = o.lift + (reduced ? 0 : Math.sin(t * 1.2 + i * 0.7) * 0.02);
        o.root.children[0].visible = true;
        o.root.children[0].traverse((ch) => {
          const m = (ch as THREE.Mesh).material as THREE.Material & { opacity?: number };
          if (m && "transparent" in m && ch !== o.ring) {
            const dim = health === "idle";
            if (m.transparent !== dim) {
              m.transparent = dim;
              m.needsUpdate = true;
            }
            m.opacity = dim ? 0.35 : 1;
          }
        });
      });
      if (!reduced) {
        const a = Math.sin(t * 0.08) * 0.12;
        camera.position.x = (Math.cos(a) * span * 0.18 - Math.sin(a) * (span * 0.95 + 3)) * distance;
        camera.position.z = (Math.sin(a) * span * 0.18 + Math.cos(a) * (span * 0.95 + 3)) * distance;
        camera.lookAt(target);
      }
      renderer.render(scene, camera);
      raf = requestAnimationFrame(loop);
    };
    raf = requestAnimationFrame(loop);

    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
      el.removeEventListener("pointermove", move);
      el.removeEventListener("pointerleave", leave);
      el.removeEventListener("click", click as unknown as EventListener);
      bin.dispose();
      renderer.dispose();
      mount.removeChild(el);
    };
    // Rebuild only when the set of routers changes; status/clients update live through refs.
  }, [layoutKey, distance]);

  if (no3d) return <No3D className={className} label={label} />;
  return <div ref={mountRef} className={className} role="img" aria-label={label} />;
}
