// @vitest-environment jsdom

import "@testing-library/jest-dom/vitest";
import { StrictMode } from "react";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { RecordingsView } from "./RecordingsView";

const maliciousName = '<img src=x onerror="alert(1)">.mp4';
const video = {
  id: 8,
  filename: maliciousName,
  created_at: "2026-11-28T15:00:00Z",
  duration_seconds: 45,
  size_bytes: 4096,
  status: "complete",
};

function successfulFetch() {
  return new Response(JSON.stringify([video]), {
    status: 200,
    headers: { "Content-Type": "application/json" },
  });
}

beforeEach(() => {
  vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => undefined);
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => undefined);
});

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("RecordingsView", () => {
  it("renders filenames as text and encodes the player URL", async () => {
    vi.stubGlobal("fetch", vi.fn().mockImplementation(() => Promise.resolve(successfulFetch())));
    render(<StrictMode><RecordingsView /></StrictMode>);

    const filename = await screen.findByText(maliciousName);
    expect(filename.tagName).toBe("P");
    expect(document.querySelector("img[src='x']")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: /assistir/i }));
    const player = screen.getByLabelText("Reprodutor de gravação") as HTMLVideoElement;
    expect(player.getAttribute("src")).toBe(`/stream/${encodeURIComponent(maliciousName)}`);
  });

  it("navigates to the previous date and reloads that date", async () => {
    const fetchMock = vi.fn().mockImplementation(() =>
      Promise.resolve(new Response("[]", { status: 200 })),
    );
    vi.stubGlobal("fetch", fetchMock);
    render(<RecordingsView />);
    await screen.findByText("Nenhuma gravação encontrada para esta data.");

    const dateInput = screen.getByLabelText("Data das gravações");
    const previousDate = new Date(`${(dateInput as HTMLInputElement).value}T00:00:00`);
    previousDate.setDate(previousDate.getDate() - 1);
    const expectedDate = [
      previousDate.getFullYear(),
      String(previousDate.getMonth() + 1).padStart(2, "0"),
      String(previousDate.getDate()).padStart(2, "0"),
    ].join("-");

    fireEvent.click(screen.getByRole("button", { name: "Dia anterior" }));
    await waitFor(() => expect(dateInput).toHaveValue(expectedDate));
    await waitFor(() => expect(fetchMock.mock.calls.at(-1)?.[0]).toBe(`/api/videos?date=${expectedDate}`));
  });

  it("deletes only after confirmation and reloads the selected date", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(successfulFetch())
      .mockResolvedValueOnce(successfulFetch())
      .mockResolvedValueOnce(new Response(null, { status: 200 }))
      .mockResolvedValueOnce(new Response("[]", { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);
    const confirmMock = vi.spyOn(window, "confirm").mockReturnValue(false);
    render(<StrictMode><RecordingsView /></StrictMode>);

    await screen.findByText(maliciousName);
    fireEvent.click(screen.getByRole("button", { name: /excluir/i }));
    expect(confirmMock).toHaveBeenCalledOnce();
    expect(fetchMock).toHaveBeenCalledTimes(2);

    confirmMock.mockReturnValue(true);
    fireEvent.click(screen.getByRole("button", { name: /excluir/i }));
    await waitFor(() => expect(fetchMock).toHaveBeenCalledTimes(4));
    expect(fetchMock.mock.calls[2]?.[0]).toBe("/api/videos/8");
    expect(fetchMock.mock.calls[2]?.[1]).toEqual(
      expect.objectContaining({ method: "DELETE" }),
    );
    expect(fetchMock.mock.calls[3]?.[0]).toMatch(/^\/api\/videos\?date=\d{4}-\d{2}-\d{2}$/);
    expect(await screen.findByText("Nenhuma gravação encontrada para esta data.")).toBeInTheDocument();
  });

  it("renders a camera filter when multiple cameras exist and appends camera_id to requests", async () => {
    const fetchMock = vi.fn().mockImplementation(() =>
      Promise.resolve(new Response("[]", { status: 200 })),
    );
    vi.stubGlobal("fetch", fetchMock);

    render(
      <RecordingsView
        cameras={[
          {
            id: "camera-01",
            name: "Frente",
            mode: "rtsp_pull",
            enabled: true,
            online: true,
            quota_pct: 60,
            segment_minutes: 10,
            offline_after_seconds: 90,
            used_bytes: 0,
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
            quota_pct: 40,
            segment_minutes: 5,
            offline_after_seconds: 90,
            used_bytes: 0,
            live_streaming: false,
            live_mjpeg_clients: 0,
            recording: { running: false },
          },
        ]}
      />,
    );

    const select = await screen.findByLabelText("Filtrar por câmera");
    fireEvent.change(select, { target: { value: "cam-push" } });

    await waitFor(() => {
      expect(fetchMock.mock.calls.at(-1)?.[0]).toMatch(/^\/api\/videos\?date=\d{4}-\d{2}-\d{2}&camera_id=cam-push$/);
    });
  });
});
