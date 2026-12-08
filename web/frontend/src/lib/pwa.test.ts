// @vitest-environment jsdom

// @ts-expect-error Node filesystem access is available in Vitest but Node types are excluded from app tsconfig.
import { existsSync, readFileSync } from "node:fs";
import { afterEach, describe, expect, it, vi } from "vitest";
import { registerServiceWorker } from "./pwa";

afterEach(() => {
  vi.restoreAllMocks();
});

describe("PWA assets and service worker registration", () => {
  it("ships a valid standalone web manifest with existing icon files", () => {
    const raw = readFileSync("public/manifest.webmanifest", "utf8");
    const manifest = JSON.parse(raw) as {
      name: string;
      display: string;
      start_url: string;
      icons: Array<{ src: string; sizes: string; type: string }>;
    };

    expect(manifest.name).toBe("DVR Residencial");
    expect(manifest.display).toBe("standalone");
    expect(manifest.start_url).toBe("/");
    expect(manifest.icons.length).toBeGreaterThanOrEqual(2);

    for (const icon of manifest.icons) {
      expect(existsSync(`public${icon.src}`)).toBe(true);
    }
    expect(existsSync("public/icons/apple-touch-icon.png")).toBe(true);
    expect(existsSync("public/icons/icon.svg")).toBe(true);
  });

  it("never intercepts API, live camera streams, or MP4 stream routes in sw.js", () => {
    const sw = readFileSync("public/sw.js", "utf8");
    expect(sw).toContain('"/api/"');
    expect(sw).toContain('"/camera/"');
    expect(sw).toContain('"/cameras/"');
    expect(sw).toContain('"/stream/"');
  });

  it("registers /sw.js when serviceWorker is available", async () => {
    const fakeReg = {} as ServiceWorkerRegistration;
    const register = vi.fn().mockResolvedValue(fakeReg);
    Object.defineProperty(navigator, "serviceWorker", {
      configurable: true,
      value: { register },
    });

    const reg = await registerServiceWorker();
    expect(register).toHaveBeenCalledWith("/sw.js", { scope: "/" });
    expect(reg).toBe(fakeReg);
  });
});
