// @vitest-environment jsdom

import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CamerasSettingsView } from "./CamerasSettingsView";
import type { CameraSummary, StorageSettings } from "@/types/api";

const sampleCameras: CameraSummary[] = [
  {
    id: "camera-01",
    name: "Frente",
    mode: "rtsp_pull",
    enabled: true,
    online: true,
    quota_pct: 60,
    segment_minutes: 10,
    offline_after_seconds: 90,
    used_bytes: 1024 * 1024 * 500,
    live_streaming: false,
    live_mjpeg_clients: 0,
    recording: { running: true },
  },
  {
    id: "cam-push",
    name: "Portao Push",
    mode: "push_ingest",
    enabled: true,
    online: true,
    quota_pct: 30,
    segment_minutes: 5,
    offline_after_seconds: 90,
    used_bytes: 1024 * 1024 * 120,
    live_streaming: false,
    live_mjpeg_clients: 0,
    recording: { running: false },
    telemetry: {
      queue_depth: 2,
      battery_pct: 84,
      source_info: "termux-ffmpeg",
    },
  },
];

const sampleStorage: StorageSettings = {
  max_usage: 50,
  target_low: 40,
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("CamerasSettingsView", () => {
  it("renders camera cards with mode badges/telemetry and global storage settings", async () => {
    const fetchMock = vi.fn().mockImplementation((input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/cameras") {
        return Promise.resolve(new Response(JSON.stringify(sampleCameras), { status: 200 }));
      }
      if (url === "/api/storage/settings") {
        return Promise.resolve(new Response(JSON.stringify(sampleStorage), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 404 }));
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<CamerasSettingsView />);

    expect(await screen.findByDisplayValue("Frente")).toBeInTheDocument();
    expect(screen.getByDisplayValue("Portao Push")).toBeInTheDocument();
    expect(screen.getByText("Local RTSP")).toBeInTheDocument();
    expect(screen.getByText("Remota Push")).toBeInTheDocument();
    expect(screen.getByText(/fila: 2/i)).toBeInTheDocument();
    expect(screen.getByText(/bateria: 84%/i)).toBeInTheDocument();
    expect(screen.getByLabelText(/iniciar limpeza em/i)).toHaveValue(50);
    expect(screen.getByLabelText(/reduzir uso até/i)).toHaveValue(40);
    expect(screen.getByText(/90\.0%\s*\/\s*100%/i)).toBeInTheDocument();
  });

  it("updates camera settings and calls onCamerasUpdated", async () => {
    const onCamerasUpdated = vi.fn();
    const fetchMock = vi.fn().mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/cameras") {
        return Promise.resolve(new Response(JSON.stringify(sampleCameras), { status: 200 }));
      }
      if (url === "/api/storage/settings") {
        return Promise.resolve(new Response(JSON.stringify(sampleStorage), { status: 200 }));
      }
      if (url === "/api/cameras/cam-push/settings" && init?.method === "PUT") {
        return Promise.resolve(new Response(init.body as string, { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 404 }));
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<CamerasSettingsView onCamerasUpdated={onCamerasUpdated} />);
    const nameInput = await screen.findByLabelText("Nome de Portao Push");
    const quotaInput = screen.getByLabelText("Cota garantida (%) de Portao Push");
    const segInput = screen.getByLabelText("Segmento (min) de Portao Push");
    const offInput = screen.getByLabelText("Timeout offline (s) de Portao Push");
    const enabledToggle = screen.getByLabelText("Ativa em Portao Push");

    fireEvent.change(nameInput, { target: { value: "Portao Novo" } });
    fireEvent.change(quotaInput, { target: { value: "35" } });
    fireEvent.change(segInput, { target: { value: "8" } });
    fireEvent.change(offInput, { target: { value: "120" } });
    fireEvent.click(enabledToggle);

    fireEvent.click(screen.getByRole("button", { name: /salvar portao novo/i }));

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(/configurações da câmera.*salvas/i);
    });

    const putCall = fetchMock.mock.calls.find(([u, i]) => u === "/api/cameras/cam-push/settings" && (i as RequestInit)?.method === "PUT");
    expect(putCall).toBeDefined();
    const sent = JSON.parse((putCall?.[1] as RequestInit).body as string) as Record<string, unknown>;
    expect(sent).toEqual({
      name: "Portao Novo",
      enabled: false,
      quota_pct: 35,
      segment_minutes: 8,
      offline_after_seconds: 120,
    });
    expect(onCamerasUpdated).toHaveBeenCalledOnce();
  });

  it("blocks camera save when total quota exceeds 100%", async () => {
    const fetchMock = vi.fn().mockImplementation((input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/cameras") {
        return Promise.resolve(new Response(JSON.stringify(sampleCameras), { status: 200 }));
      }
      if (url === "/api/storage/settings") {
        return Promise.resolve(new Response(JSON.stringify(sampleStorage), { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 404 }));
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<CamerasSettingsView />);
    const quotaInput = await screen.findByLabelText("Cota garantida (%) de Portao Push");
    fireEvent.change(quotaInput, { target: { value: "50" } }); // 60 + 50 = 110%

    fireEvent.click(screen.getByRole("button", { name: /salvar portao push/i }));

    expect(await screen.findByRole("alert")).toHaveTextContent(/excede 100%/i);
    expect(fetchMock.mock.calls.some(([u]) => u === "/api/cameras/cam-push/settings")).toBe(false);
  });

  it("updates global storage settings via PUT /api/storage/settings", async () => {
    const fetchMock = vi.fn().mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url === "/api/cameras") {
        return Promise.resolve(new Response(JSON.stringify(sampleCameras), { status: 200 }));
      }
      if (url === "/api/storage/settings" && (!init?.method || init.method === "GET")) {
        return Promise.resolve(new Response(JSON.stringify(sampleStorage), { status: 200 }));
      }
      if (url === "/api/storage/settings" && init?.method === "PUT") {
        return Promise.resolve(new Response(init.body as string, { status: 200 }));
      }
      return Promise.resolve(new Response("{}", { status: 404 }));
    });
    vi.stubGlobal("fetch", fetchMock);

    render(<CamerasSettingsView />);
    const maxInput = await screen.findByLabelText(/iniciar limpeza em/i);
    const targetInput = screen.getByLabelText(/reduzir uso até/i);

    fireEvent.change(maxInput, { target: { value: "70" } });
    fireEvent.change(targetInput, { target: { value: "55" } });
    fireEvent.click(screen.getByRole("button", { name: /salvar retenção/i }));

    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent(/limites de armazenamento salvos/i);
    });
    const putCall = fetchMock.mock.calls.find(([u, i]) => u === "/api/storage/settings" && (i as RequestInit)?.method === "PUT");
    expect(putCall).toBeDefined();
    expect(JSON.parse((putCall?.[1] as RequestInit).body as string)).toEqual({
      max_usage: 70,
      target_low: 55,
    });
  });
});
