"use client";

import { useEffect, useRef, useState } from "react";
import * as THREE from "three";

import type { RouterStatus } from "@/lib/routers";

import { No3D } from "./no-3d";

import {
  addFloor,
  addStudioLights,
  Bin,
  buildRouterModel,
  C,
  contactShadow,
  fitCamera,
  mountRenderer,
  type PortState,
  prefersReducedMotion,
  STATUS_HEX,
} from "./router-model";

export type ClientCounts = { pppoe: number; hotspot: number; dhcp: number; wireless: number };
export type TunnelStage = "waiting" | "up" | "online";

export const CLIENT_KINDS: { key: keyof ClientCounts; label: string; hex: number; css: string }[] = [
  { key: "pppoe", label: "PPPoE", hex: 0xffffff, css: "#ffffff" },
  { key: "hotspot", label: "Hotspot", hex: 0xbdbdbd, css: "#bdbdbd" },
  { key: "dhcp", label: "DHCP", hex: 0x8a8a8a, css: "#8a8a8a" },
  { key: "wireless", label: "Wi-Fi", hex: 0x5c5c5c, css: "#5c5c5c" },
];

const MAX_CLIENTS = 160;
const MAX_CONN_PARTICLES = 480;
const SPARKS = 90;
const FLOOR_Y = -0.95;
const HOVER_Y = 0.15; // the case floats this far above y = 0; the floor is lower still

type Props = {
  status: RouterStatus;
  ports: PortState[];
  clients?: ClientCounts;
  connections?: number;
  throughputBps?: number;
  tunnel?: TunnelStage; // registration mode: draws the Syltech core and the tunnel
  hoveredPort?: number | null;
  onPortHover?: (index: number | null) => void;
  onPortSelect?: (index: number | null) => void;
  className?: string;
  label: string;
};

/**
 * One router, in detail. Everything drawn is real data:
 *  - status LED: green online · amber verifying (blinks) · red offline / failing · dark waiting
 *  - port LEDs: green link (flicker with traffic) · red new errors · dark no link
 *  - client rings: one dot per connected client, by kind (capped at 160 dots)
 *  - particle shell: connection-tracking entries (1 dot ≈ 3 connections)
 *  - red sparks: ports whose error counters rose since the last check
 */
export function RouterScene(props: Props) {
  const mountRef = useRef<HTMLDivElement>(null);
  const [no3d, setNo3d] = useState(false);
  const live = useRef(props);
  live.current = props;
  const portCount = Math.min(Math.max(props.ports.length || 5, 1), 10);
  const tunnelMode = props.tunnel !== undefined;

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
    el.style.cursor = "grab";
    el.style.touchAction = "pan-y";

    const scene = new THREE.Scene();
    const camera = new THREE.PerspectiveCamera(30, 1, 0.1, 200);
    addStudioLights(scene);
    addFloor(scene, bin, FLOOR_Y, 24);
    const shadow = contactShadow(bin, 2.9, 0.75);
    shadow.position.y = FLOOR_Y + 0.01;
    scene.add(shadow);

    // --- router -------------------------------------------------------------------------------
    const model = buildRouterModel(bin, portCount);
    const pivot = new THREE.Group(); // rotates; model is centred on it
    model.group.position.set(0, 0, 0);
    pivot.add(model.group);
    pivot.position.y = HOVER_Y;
    scene.add(pivot);
    const routerCentre = new THREE.Vector3(0, HOVER_Y + 0.5, 0);

    // --- clients (instanced dots) + their links + packets -------------------------------------
    const dotGeo = bin.add(new THREE.SphereGeometry(0.085, 12, 12));
    const dotMat = bin.add(new THREE.MeshBasicMaterial({ color: 0xffffff }));
    const dots = new THREE.InstancedMesh(dotGeo, dotMat, MAX_CLIENTS);
    dots.count = 0;
    dots.instanceMatrix.setUsage(THREE.DynamicDrawUsage);
    const clientField = new THREE.Group();
    clientField.add(dots);
    scene.add(clientField);

    const linkPos = new Float32Array(MAX_CLIENTS * 6);
    const linkGeo = bin.add(new THREE.BufferGeometry());
    linkGeo.setAttribute("position", new THREE.BufferAttribute(linkPos, 3).setUsage(THREE.DynamicDrawUsage));
    const links = new THREE.LineSegments(linkGeo, bin.add(new THREE.LineBasicMaterial({ color: 0xffffff, transparent: true, opacity: 0.1 })));
    clientField.add(links);

    const pktPos = new Float32Array(MAX_CLIENTS * 3);
    const pktGeo = bin.add(new THREE.BufferGeometry());
    pktGeo.setAttribute("position", new THREE.BufferAttribute(pktPos, 3).setUsage(THREE.DynamicDrawUsage));
    const packets = new THREE.Points(pktGeo, bin.add(new THREE.PointsMaterial({ color: 0xffffff, size: 0.07, transparent: true, opacity: 0.9 })));
    clientField.add(packets);

    let clientTargets: THREE.Vector3[] = [];
    let clientKey = "";
    const tmp = new THREE.Object3D();
    const layoutClients = (c: ClientCounts | undefined) => {
      const key = JSON.stringify(c ?? {});
      if (key === clientKey) return;
      clientKey = key;
      clientTargets = [];
      let idx = 0;
      CLIENT_KINDS.forEach((kind, ring) => {
        const n = Math.min(c?.[kind.key] ?? 0, MAX_CLIENTS - idx);
        const r = 4.0 + ring * 0.75;
        for (let i = 0; i < n; i++) {
          const a = (i / Math.max(n, 1)) * Math.PI * 2 + ring * 0.4;
          const p = new THREE.Vector3(Math.cos(a) * r, HOVER_Y + 0.3 + Math.sin(i * 2.3 + ring) * 0.35, Math.sin(a) * r * 0.82);
          tmp.position.copy(p);
          tmp.updateMatrix();
          dots.setMatrixAt(idx, tmp.matrix);
          dots.setColorAt(idx, new THREE.Color(kind.hex));
          clientTargets.push(p);
          linkPos.set([routerCentre.x, routerCentre.y, routerCentre.z, p.x, p.y, p.z], idx * 6);
          idx++;
        }
      });
      dots.count = idx;
      dots.instanceMatrix.needsUpdate = true;
      if (dots.instanceColor) dots.instanceColor.needsUpdate = true;
      linkGeo.setDrawRange(0, idx * 2);
      linkGeo.attributes.position.needsUpdate = true;
      pktGeo.setDrawRange(0, idx);
    };

    // --- connections shell ----------------------------------------------------------------------
    const connPos = new Float32Array(MAX_CONN_PARTICLES * 3);
    for (let i = 0; i < MAX_CONN_PARTICLES; i++) {
      const r = 1.9 + Math.random() * 1.3;
      const th = Math.random() * Math.PI * 2;
      const ph = Math.acos(2 * Math.random() - 1);
      connPos.set([r * Math.sin(ph) * Math.cos(th), HOVER_Y + 0.4 + r * Math.cos(ph) * 0.45, r * Math.sin(ph) * Math.sin(th)], i * 3);
    }
    const connGeo = bin.add(new THREE.BufferGeometry());
    connGeo.setAttribute("position", new THREE.BufferAttribute(connPos, 3));
    const conn = new THREE.Points(connGeo, bin.add(new THREE.PointsMaterial({ color: 0xffffff, size: 0.028, transparent: true, opacity: 0.45 })));
    scene.add(conn);

    // --- error sparks ---------------------------------------------------------------------------
    const sparkPos = new Float32Array(SPARKS * 3);
    const sparkVel = new Float32Array(SPARKS * 3);
    const sparkLife = new Float32Array(SPARKS);
    const sparkGeo = bin.add(new THREE.BufferGeometry());
    sparkGeo.setAttribute("position", new THREE.BufferAttribute(sparkPos, 3).setUsage(THREE.DynamicDrawUsage));
    const sparks = new THREE.Points(sparkGeo, bin.add(new THREE.PointsMaterial({ color: C.red, size: 0.07, transparent: true, opacity: 0.95 })));
    model.group.add(sparks); // in router space: they leave the faulty port mouths

    // --- registration: Syltech core + tunnel ----------------------------------------------------
    const core = new THREE.Group();
    const corePos = new THREE.Vector3(-6.2, 2.2, -4.5);
    const tunnelGeo = bin.add(new THREE.BufferGeometry());
    tunnelGeo.setAttribute("position", new THREE.BufferAttribute(new Float32Array(64 * 3), 3));
    const tunnelDash = bin.add(new THREE.LineDashedMaterial({ color: 0x8a8a8a, dashSize: 0.18, gapSize: 0.16 }));
    const tunnelSolid = bin.add(new THREE.LineBasicMaterial({ color: 0xffffff }));
    const tunnel = new THREE.Line<THREE.BufferGeometry, THREE.Material>(tunnelGeo, tunnelDash);
    const tunnelPkt = new THREE.Points(bin.add(new THREE.BufferGeometry()), bin.add(new THREE.PointsMaterial({ color: 0xffffff, size: 0.12 })));
    const tunnelPktPos = new Float32Array(6 * 3);
    tunnelPkt.geometry.setAttribute("position", new THREE.BufferAttribute(tunnelPktPos, 3).setUsage(THREE.DynamicDrawUsage));
    const curve = new THREE.QuadraticBezierCurve3(new THREE.Vector3(0, HOVER_Y + 1.0, 0), new THREE.Vector3(-3.4, 3.6, -1.6), corePos);
    if (tunnelMode) {
      const ring = new THREE.Mesh(bin.add(new THREE.TorusGeometry(0.62, 0.03, 12, 64)), bin.add(new THREE.MeshBasicMaterial({ color: 0xffffff })));
      const ring2 = new THREE.Mesh(bin.add(new THREE.TorusGeometry(0.95, 0.012, 8, 64)), bin.add(new THREE.MeshBasicMaterial({ color: 0x6a6a6a })));
      const ball = new THREE.Mesh(bin.add(new THREE.IcosahedronGeometry(0.32, 1)), bin.add(new THREE.MeshStandardMaterial({ color: 0xe6e6e6, flatShading: true })));
      ring2.rotation.x = Math.PI / 2;
      core.add(ring, ring2, ball);
      core.position.copy(corePos);
      scene.add(core);
      const pts = curve.getPoints(63);
      (tunnelGeo.attributes.position as THREE.BufferAttribute).set(pts.flatMap((p) => [p.x, p.y, p.z]));
      tunnel.computeLineDistances();
      scene.add(tunnel, tunnelPkt);
    }

    // --- camera -----------------------------------------------------------------------------------
    const camTarget = new THREE.Vector3(tunnelMode ? -1.6 : 0, HOVER_Y + 0.6, tunnelMode ? -1 : 0);
    const placeCamera = (wide: boolean) => {
      if (tunnelMode) camera.position.set(2.5, 4.6, 12.5);
      else if (wide) camera.position.set(0, 4.6, 14.5);
      else camera.position.set(0, 2.9, 9.8);
      camera.lookAt(camTarget);
    };
    let wide = false;
    placeCamera(false);

    // --- interaction: drag to rotate, hover/click ports -------------------------------------------
    const ray = new THREE.Raycaster();
    const ndc = new THREE.Vector2();
    let drag: number | null = null;
    let dragMoved = 0;
    let hovered: number | null = null;
    let userYaw = 0;
    const pick = (e: PointerEvent): number | null => {
      const r = el.getBoundingClientRect();
      ndc.set(((e.clientX - r.left) / r.width) * 2 - 1, -((e.clientY - r.top) / r.height) * 2 + 1);
      ray.setFromCamera(ndc, camera);
      const hit = ray.intersectObjects(model.portMeshes, false)[0];
      return hit ? (hit.object.userData.index as number) : null;
    };
    const down = (e: PointerEvent) => {
      drag = e.clientX;
      dragMoved = 0;
      el.setPointerCapture(e.pointerId);
    };
    const move = (e: PointerEvent) => {
      if (drag !== null) {
        userYaw += (e.clientX - drag) * 0.01;
        dragMoved += Math.abs(e.clientX - drag);
        drag = e.clientX;
        el.style.cursor = "grabbing";
        return;
      }
      const p = pick(e);
      if (p !== hovered) {
        hovered = p;
        live.current.onPortHover?.(p);
      }
      el.style.cursor = p !== null ? "pointer" : "grab";
    };
    const up = (e: PointerEvent) => {
      if (drag !== null && dragMoved < 4) live.current.onPortSelect?.(pick(e));
      drag = null;
      el.style.cursor = "grab";
    };
    const leave = () => {
      if (hovered !== null) {
        hovered = null;
        live.current.onPortHover?.(null);
      }
    };
    el.addEventListener("pointerdown", down);
    el.addEventListener("pointermove", move);
    el.addEventListener("pointerup", up);
    el.addEventListener("pointerleave", leave);

    const ro = new ResizeObserver(() => fitCamera(renderer, camera, mount));
    ro.observe(mount);
    fitCamera(renderer, camera, mount);

    // --- frame loop -------------------------------------------------------------------------------
    let raf = 0;
    let last = performance.now();
    const t0 = last;
    const pktT = new Float32Array(MAX_CLIENTS).map(() => Math.random());
    const portWorld = model.portPositions;
    const loop = (now: number) => {
      const dt = Math.min((now - last) / 1000, 0.05);
      last = now;
      const t = (now - t0) / 1000;
      const p = live.current;
      const online = p.status === "online";

      // Ports face the camera: a gentle sway instead of a full spin, paused while hovering.
      const sway = reduced || hovered !== null || p.hoveredPort != null ? 0 : Math.sin(t * 0.35) * 0.38;
      pivot.rotation.y = -0.42 + sway + userYaw;
      pivot.position.y = HOVER_Y + (reduced ? 0 : Math.sin(t * 1.1) * 0.05);
      shadow.scale.setScalar(1 - (pivot.position.y - HOVER_Y) * 0.6);

      // Status LED.
      const blinkOn = reduced || Math.sin(t * 6) > -0.3;
      model.statusLed.color.setHex(p.status === "connecting" && !blinkOn ? C.off : STATUS_HEX[p.status]);

      // Port LEDs + sparks.
      const faulty: number[] = [];
      model.portLeds.forEach((m, i) => {
        const port = p.ports[i];
        const errors = (port?.errors_delta ?? 0) > 0;
        if (errors && online) {
          faulty.push(i);
          m.color.setHex(Math.sin(t * 8 + i) > 0 ? C.red : 0x5a1712);
        } else if (online && port?.running) {
          const busy = (port.rx_bps ?? 0) + (port.tx_bps ?? 0) > 0 ? 14 : 5;
          m.color.setHex(reduced || Math.sin(t * busy + i * 1.7) > -0.25 ? C.green : C.greenDim);
        } else m.color.setHex(C.off);
      });
      const hp = p.hoveredPort ?? hovered;
      if (hp != null && model.portMeshes[hp]) {
        model.portHighlight.visible = true;
        model.portHighlight.position.copy(model.portMeshes[hp].position);
      } else model.portHighlight.visible = false;

      for (let i = 0; i < SPARKS; i++) {
        if (sparkLife[i] > 0) {
          sparkLife[i] -= dt;
          sparkPos[i * 3] += sparkVel[i * 3] * dt;
          sparkPos[i * 3 + 1] += sparkVel[i * 3 + 1] * dt;
          sparkPos[i * 3 + 2] += sparkVel[i * 3 + 2] * dt;
          sparkVel[i * 3 + 1] -= 2.5 * dt;
        } else if (faulty.length && !reduced && Math.random() < 0.08) {
          const src = portWorld[faulty[Math.floor(Math.random() * faulty.length)]];
          sparkPos.set([src.x, src.y, src.z], i * 3);
          sparkVel.set([(Math.random() - 0.5) * 1.2, Math.random() * 1.4, 0.8 + Math.random() * 1.2], i * 3);
          sparkLife[i] = 0.6 + Math.random() * 0.5;
        } else sparkPos.set([0, -100, 0], i * 3);
      }
      sparkGeo.attributes.position.needsUpdate = true;

      // Clients, links and packets.
      layoutClients(online ? p.clients : undefined);
      const hasClients = clientTargets.length > 0;
      if (hasClients !== wide && !tunnelMode) {
        wide = hasClients;
        placeCamera(wide);
      }
      clientField.rotation.y = reduced ? 0 : t * 0.04;
      const speed = 0.12 + Math.log10(1 + (p.throughputBps ?? 0)) / 22;
      for (let i = 0; i < clientTargets.length; i++) {
        pktT[i] = (pktT[i] + dt * speed * (i % 2 ? 1 : -1) + 1) % 1;
        const c = clientTargets[i];
        pktPos[i * 3] = routerCentre.x + (c.x - routerCentre.x) * pktT[i];
        pktPos[i * 3 + 1] = routerCentre.y + (c.y - routerCentre.y) * pktT[i];
        pktPos[i * 3 + 2] = routerCentre.z + (c.z - routerCentre.z) * pktT[i];
      }
      pktGeo.attributes.position.needsUpdate = true;

      // Connections shell.
      const nConn = online ? Math.min(Math.round((p.connections ?? 0) / 3), MAX_CONN_PARTICLES) : 0;
      connGeo.setDrawRange(0, nConn);
      conn.rotation.y = reduced ? 0 : -t * 0.06;

      // Tunnel (registration).
      if (tunnelMode) {
        const stage = p.tunnel ?? "waiting";
        tunnel.material = stage === "waiting" ? tunnelDash : tunnelSolid;
        if (stage === "waiting" && !reduced) tunnelDash.dashSize = 0.18 + Math.abs(Math.sin(t * 1.4)) * 0.12;
        core.rotation.y = t * 0.5;
        tunnelPkt.visible = stage !== "waiting";
        for (let k = 0; k < 6; k++) {
          const u = (t * (stage === "online" ? 0.45 : 0.25) + k / 6) % 1;
          const pt = curve.getPoint(k % 2 ? u : 1 - u);
          tunnelPktPos.set([pt.x, pt.y, pt.z], k * 3);
        }
        tunnelPkt.geometry.attributes.position.needsUpdate = true;
        (tunnelPkt.material as THREE.PointsMaterial).color.setHex(stage === "online" ? C.green : 0xffffff);
      }

      renderer.render(scene, camera);
      raf = requestAnimationFrame(loop);
    };
    raf = requestAnimationFrame(loop);

    return () => {
      cancelAnimationFrame(raf);
      ro.disconnect();
      el.removeEventListener("pointerdown", down);
      el.removeEventListener("pointermove", move);
      el.removeEventListener("pointerup", up);
      el.removeEventListener("pointerleave", leave);
      dots.dispose();
      bin.dispose();
      renderer.dispose();
      mount.removeChild(el);
    };
  }, [portCount, tunnelMode]);

  if (no3d) return <No3D className={props.className} label={props.label} />;
  return <div ref={mountRef} className={props.className} role="img" aria-label={props.label} />;
}
