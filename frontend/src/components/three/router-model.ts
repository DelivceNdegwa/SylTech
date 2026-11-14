import * as THREE from "three";

import type { RouterStatus } from "@/lib/routers";

/** Status colours shared by every 3D view. Colour always means state, never decoration. */
export const C = {
  green: 0x12b76a,
  greenDim: 0x0a5c36,
  amber: 0xf5a524,
  red: 0xf04438,
  off: 0x2f2f2f,
  white: 0xffffff,
};

export const STATUS_HEX: Record<RouterStatus, number> = {
  online: C.green,
  connecting: C.amber,
  pending: C.off,
  offline: C.red,
  error: C.red,
};

export type PortState = {
  name: string;
  running: boolean;
  rx_bps?: number;
  tx_bps?: number;
  errors_delta?: number;
  errors?: number;
};

/** Tracks every geometry/material created so a scene can be torn down without GPU leaks. */
export class Bin {
  private items: { dispose: () => void }[] = [];
  add<T extends { dispose: () => void }>(x: T): T {
    this.items.push(x);
    return x;
  }
  dispose() {
    this.items.forEach((i) => i.dispose());
    this.items = [];
  }
}

export type RouterModel = {
  group: THREE.Group;
  portMeshes: THREE.Mesh[]; // for hover picking (userData.index = port index)
  portLeds: THREE.MeshBasicMaterial[];
  portHighlight: THREE.LineSegments; // white outline moved onto the hovered port
  statusLed: THREE.MeshBasicMaterial;
  portPositions: THREE.Vector3[]; // world-ish positions (group space) of each port mouth
};

/**
 * A greyscale MikroTik in an RB951-style case: 4.2 × 0.85 × 2.6 units, ports on the +Z face.
 * The bottom of the case sits at y = 0 (callers place the group above their floor).
 */
export function buildRouterModel(bin: Bin, portCount: number, opts: { detail?: boolean } = {}): RouterModel {
  const detail = opts.detail ?? true;
  const group = new THREE.Group();
  const H = 0.85;

  const bodyGeo = bin.add(new THREE.BoxGeometry(4.2, H, 2.6));
  const body = new THREE.Mesh(bodyGeo, bin.add(new THREE.MeshStandardMaterial({ color: 0xdedede, roughness: 0.55, metalness: 0.05 })));
  body.position.y = H / 2;
  group.add(body);
  const edges = new THREE.LineSegments(bin.add(new THREE.EdgesGeometry(bodyGeo)), bin.add(new THREE.LineBasicMaterial({ color: 0x7a7a7a })));
  edges.position.y = H / 2;
  group.add(edges);

  if (detail) {
    const ventGeo = bin.add(new THREE.BoxGeometry(0.06, 0.02, 1.2));
    const ventMat = bin.add(new THREE.MeshStandardMaterial({ color: 0x8a8a8a, roughness: 1 }));
    for (let i = 0; i < 14; i++) {
      const v = new THREE.Mesh(ventGeo, ventMat);
      v.position.set(-1.3 + i * 0.2, H + 0.005, -0.3);
      group.add(v);
    }
    const ant = new THREE.Mesh(bin.add(new THREE.CylinderGeometry(0.04, 0.04, 0.5, 12)), bin.add(new THREE.MeshStandardMaterial({ color: 0xbdbdbd })));
    ant.position.set(1.8, H + 0.25, -1.0);
    group.add(ant);
    const plate = new THREE.Mesh(bin.add(new THREE.PlaneGeometry(0.75, 0.12)), bin.add(new THREE.MeshBasicMaterial({ color: 0xb5b5b5 })));
    plate.position.set(1.62, H / 2 - 0.24, 1.311);
    group.add(plate);
  }

  const count = Math.min(Math.max(portCount || 5, 1), 10);
  const pitch = Math.min(0.62, 3.3 / count);
  const pw = Math.min(0.46, pitch - 0.12);
  const portGeo = bin.add(new THREE.BoxGeometry(pw, 0.36, 0.08));
  const portMat = bin.add(new THREE.MeshStandardMaterial({ color: 0x161616, roughness: 0.8 }));
  const pinGeo = bin.add(new THREE.BoxGeometry(Math.max(pw - 0.16, 0.08), 0.06, 0.02));
  const pinMat = bin.add(new THREE.MeshStandardMaterial({ color: 0x9a9a9a, metalness: 0.8, roughness: 0.3 }));
  const ledGeo = bin.add(new THREE.BoxGeometry(0.09, 0.05, 0.02));
  const portMeshes: THREE.Mesh[] = [];
  const portLeds: THREE.MeshBasicMaterial[] = [];
  const portPositions: THREE.Vector3[] = [];
  for (let i = 0; i < count; i++) {
    const x = -1.62 + i * pitch + pitch / 2 - 0.05;
    const port = new THREE.Mesh(portGeo, portMat);
    port.position.set(x, H / 2 - 0.08, 1.31);
    port.userData.index = i;
    group.add(port);
    portMeshes.push(port);
    portPositions.push(new THREE.Vector3(x, H / 2 - 0.08, 1.36));
    const pin = new THREE.Mesh(pinGeo, pinMat);
    pin.position.set(x, H / 2, 1.355);
    group.add(pin);
    const m = bin.add(new THREE.MeshBasicMaterial({ color: C.off }));
    const led = new THREE.Mesh(ledGeo, m);
    led.position.set(x + Math.min(0.13, pw / 2 - 0.04), H / 2 + 0.22, 1.315);
    group.add(led);
    portLeds.push(m);
  }

  const hlGeo = bin.add(new THREE.EdgesGeometry(bin.add(new THREE.BoxGeometry(pw + 0.08, 0.44, 0.12))));
  const portHighlight = new THREE.LineSegments(hlGeo, bin.add(new THREE.LineBasicMaterial({ color: 0xffffff })));
  portHighlight.visible = false;
  group.add(portHighlight);

  const statusLed = bin.add(new THREE.MeshBasicMaterial({ color: C.off }));
  const sl = new THREE.Mesh(bin.add(new THREE.CircleGeometry(0.055, 20)), statusLed);
  sl.position.set(1.78, H / 2 + 0.2, 1.311);
  group.add(sl);

  return { group, portMeshes, portLeds, portHighlight, statusLed, portPositions };
}

export function addStudioLights(scene: THREE.Scene) {
  scene.add(new THREE.HemisphereLight(0xffffff, 0x1a1a1a, 0.95));
  const key = new THREE.DirectionalLight(0xffffff, 1.0);
  key.position.set(4, 7, 5);
  scene.add(key);
  const rim = new THREE.DirectionalLight(0xffffff, 0.45);
  rim.position.set(-5, 3, -4);
  scene.add(rim);
}

/** Floor grid + soft contact shadow. The grid sits well below the device so it never cuts through it. */
export function addFloor(scene: THREE.Scene, bin: Bin, y: number, size = 18) {
  const grid = new THREE.GridHelper(size, size * 2, 0x3a3a3a, 0x181818);
  grid.position.y = y;
  bin.add(grid.geometry);
  bin.add(grid.material as THREE.Material);
  scene.add(grid);
}

export function contactShadow(bin: Bin, radius = 2.6, opacity = 0.55) {
  // Radial alpha texture: dark centre fading out, like a soft shadow on the floor.
  const c = document.createElement("canvas");
  c.width = c.height = 128;
  const g = c.getContext("2d")!;
  const grad = g.createRadialGradient(64, 64, 4, 64, 64, 64);
  grad.addColorStop(0, `rgba(0,0,0,${opacity})`);
  grad.addColorStop(1, "rgba(0,0,0,0)");
  g.fillStyle = grad;
  g.fillRect(0, 0, 128, 128);
  const tex = bin.add(new THREE.CanvasTexture(c));
  const m = new THREE.Mesh(bin.add(new THREE.PlaneGeometry(radius * 2, radius * 1.3)), bin.add(new THREE.MeshBasicMaterial({ map: tex, transparent: true, depthWrite: false })));
  m.rotation.x = -Math.PI / 2;
  return m;
}

/** Minimal renderer lifecycle: sizing to the mount, pixel ratio, teardown. */
/** Null when this device can't do WebGL (no GPU, hardware acceleration off, blocklisted driver).
 *  Callers then show a quiet fallback instead of crashing the page. */
export function mountRenderer(mount: HTMLElement): { renderer: THREE.WebGLRenderer; el: HTMLCanvasElement } | null {
  let renderer: THREE.WebGLRenderer;
  try {
    renderer = new THREE.WebGLRenderer({ antialias: true, alpha: true });
  } catch {
    return null;
  }
  renderer.setPixelRatio(Math.min(window.devicePixelRatio, 2));
  mount.appendChild(renderer.domElement);
  const el = renderer.domElement;
  el.style.width = "100%";
  el.style.height = "100%";
  el.style.display = "block";
  return { renderer, el };
}

export function fitCamera(renderer: THREE.WebGLRenderer, camera: THREE.PerspectiveCamera, mount: HTMLElement) {
  const { width, height } = mount.getBoundingClientRect();
  const w = Math.max(width, 10);
  const h = Math.max(height, 10);
  renderer.setSize(w, h, false);
  camera.aspect = w / h;
  camera.updateProjectionMatrix();
}

export const prefersReducedMotion = () =>
  typeof window !== "undefined" && window.matchMedia("(prefers-reduced-motion: reduce)").matches;
