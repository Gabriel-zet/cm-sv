// @vitest-environment jsdom

import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import Hls from "hls.js";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { LiveView } from "./LiveView";

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

beforeEach(() => {
  vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => undefined);
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => undefined);
  vi.spyOn(HTMLMediaElement.prototype, "play").mockImplementation(() => Promise.resolve());
});

describe("LiveView", () => {
  it("explains when the active camera stream cannot be loaded", () => {
    render(<LiveView active />);
    const image = screen.getByTestId("live-player");
    fireEvent.error(image);

    expect(screen.getByRole("status")).toHaveTextContent("Não foi possível conectar à transmissão ao vivo.");
    expect(image).not.toHaveAttribute("src");
  });

  it("starts MJPEG only while active and clears the source when inactive", () => {
    const { rerender } = render(<LiveView active={false} />);
    const image = screen.getByTestId("live-player");

    expect(image).not.toHaveAttribute("src");
    rerender(<LiveView active />);
    expect(image.getAttribute("src")).toMatch(/^\/camera\/live\.mjpg\?t=\d+$/);
    rerender(<LiveView active={false} />);
    expect(image).not.toHaveAttribute("src");
  });

  it("exposes a responsive vertical viewport and live transport controls", () => {
    render(<LiveView active />);

    expect(screen.getByTestId("live-viewport")).toHaveClass("live-viewport");
    expect(screen.getByRole("tab", { name: "MJPEG" })).toHaveAttribute("aria-selected", "true");
    expect(screen.getByRole("tab", { name: "HLS" })).toHaveAttribute("aria-selected", "false");
  });

  it("switches to native HLS and clears the MJPEG source when hls.js is not supported", async () => {
    vi.spyOn(Hls, "isSupported").mockReturnValue(false);
    vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockReturnValue("probably");
    render(<LiveView active />);

    const image = screen.getByTestId("live-player");
    fireEvent.click(screen.getByRole("tab", { name: "HLS" }));

    expect(image).not.toHaveAttribute("src");
    await waitFor(() => {
      expect(screen.getByTestId("live-video")).toHaveAttribute("src", "/camera/live.m3u8");
    });
    expect(screen.getByTestId("live-video")).toHaveAttribute("autoplay");
  });

  it("uses hls.js via MSE when supported and destroys it on cleanup or switch", async () => {
    vi.spyOn(Hls, "isSupported").mockReturnValue(true);
    const loadSource = vi.spyOn(Hls.prototype, "loadSource").mockImplementation(() => undefined);
    const attachMedia = vi.spyOn(Hls.prototype, "attachMedia").mockImplementation(() => undefined);
    const destroy = vi.spyOn(Hls.prototype, "destroy").mockImplementation(() => undefined);

    const { rerender } = render(<LiveView active />);
    fireEvent.click(screen.getByRole("tab", { name: "HLS" }));

    const video = screen.getByTestId("live-video");
    expect(screen.getByTestId("live-player")).not.toHaveAttribute("src");
    await waitFor(() => {
      expect(loadSource).toHaveBeenCalledWith("/camera/live.m3u8");
    });
    expect(attachMedia).toHaveBeenCalledWith(video);

    rerender(<LiveView active={false} />);
    expect(destroy).toHaveBeenCalled();
  });

  it("explains when neither hls.js nor native HLS is available without removing MJPEG", async () => {
    vi.spyOn(Hls, "isSupported").mockReturnValue(false);
    vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockReturnValue("");
    render(<LiveView active />);

    fireEvent.click(screen.getByRole("tab", { name: "HLS" }));
    await waitFor(() => {
      expect(screen.getByRole("status")).toHaveTextContent("HLS não é suportado");
    });
    expect(screen.getByTestId("live-video")).not.toHaveAttribute("src");

    fireEvent.click(screen.getByRole("tab", { name: "MJPEG" }));
    expect(screen.getByTestId("live-player").getAttribute("src")).toMatch(/^\/camera\/live\.mjpg\?t=\d+$/);
  });

  it("clears the selected video source when the live view becomes inactive", async () => {
    vi.spyOn(Hls, "isSupported").mockReturnValue(false);
    vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockReturnValue("probably");
    const { rerender } = render(<LiveView active />);

    fireEvent.click(screen.getByRole("tab", { name: "HLS" }));
    const video = screen.getByTestId("live-video") as HTMLVideoElement;
    await waitFor(() => {
      expect(video).toHaveAttribute("src", "/camera/live.m3u8");
    });

    const pause = vi.spyOn(video, "pause").mockImplementation(() => undefined);
    const load = vi.spyOn(video, "load").mockImplementation(() => undefined);

    rerender(<LiveView active={false} />);

    expect(video).not.toHaveAttribute("src");
    expect(pause).toHaveBeenCalled();
    expect(load).toHaveBeenCalled();
  });

  it("releases the HLS player when the stream errors", async () => {
    vi.spyOn(Hls, "isSupported").mockReturnValue(false);
    vi.spyOn(HTMLMediaElement.prototype, "canPlayType").mockReturnValue("probably");
    render(<LiveView active />);
    fireEvent.click(screen.getByRole("tab", { name: "HLS" }));

    const video = screen.getByTestId("live-video") as HTMLVideoElement;
    await waitFor(() => {
      expect(video).toHaveAttribute("src", "/camera/live.m3u8");
    });

    const pause = vi.spyOn(video, "pause").mockImplementation(() => undefined);
    const load = vi.spyOn(video, "load").mockImplementation(() => undefined);
    fireEvent.error(video);

    expect(screen.getByRole("status")).toHaveTextContent("Não foi possível conectar à transmissão ao vivo.");
    expect(video).not.toHaveAttribute("src");
    expect(pause).toHaveBeenCalled();
    expect(load).toHaveBeenCalled();
  });

  it("switches between full, top, and bottom camera lenses without restarting the stream", () => {
    render(<LiveView active />);
    const viewport = screen.getByTestId("live-viewport");
    const image = screen.getByTestId("live-player");
    const initialSrc = image.getAttribute("src");

    expect(viewport).toHaveAttribute("data-lens", "full");
    expect(screen.getByRole("tab", { name: "Completa" })).toHaveAttribute("aria-selected", "true");

    fireEvent.click(screen.getByRole("tab", { name: "Superior" }));
    expect(viewport).toHaveAttribute("data-lens", "top");
    expect(viewport).toHaveClass("live-viewport--lens-top");
    expect(image).toHaveClass("lens-media--top");
    expect(image.getAttribute("src")).toBe(initialSrc);
    expect(screen.getByText(/câmera superior 16:9/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole("tab", { name: "Inferior" }));
    expect(viewport).toHaveAttribute("data-lens", "bottom");
    expect(viewport).toHaveClass("live-viewport--lens-bottom");
    expect(image).toHaveClass("lens-media--bottom");
    expect(image.getAttribute("src")).toBe(initialSrc);
    expect(screen.getByText(/câmera inferior 16:9/)).toBeInTheDocument();
  });

  it("pauses the live stream when the page is hidden in background and resumes when visible", () => {
    let visibility: DocumentVisibilityState = "visible";
    Object.defineProperty(document, "visibilityState", {
      configurable: true,
      get: () => visibility,
    });

    render(<LiveView active />);
    const image = screen.getByTestId("live-player");
    expect(image.getAttribute("src")).toMatch(/^\/camera\/live\.mjpg\?t=\d+$/);

    visibility = "hidden";
    fireEvent(document, new Event("visibilitychange"));
    expect(image).not.toHaveAttribute("src");

    visibility = "visible";
    fireEvent(document, new Event("visibilitychange"));
    expect(image.getAttribute("src")).toMatch(/^\/camera\/live\.mjpg\?t=\d+$/);
  });

  it("shows camera selector for multi-camera setups, routes push_ingest via /cameras/{id}/live.mjpg, and disables HLS for push_ingest", () => {
    render(
      <LiveView
        active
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

    const image = screen.getByTestId("live-player");
    expect(image.getAttribute("src")).toMatch(/^\/cameras\/camera-01\/live\.mjpg\?t=\d+$/);

    fireEvent.click(screen.getByRole("tab", { name: "HLS" }));
    expect(screen.getByRole("tab", { name: "HLS" })).toHaveAttribute("aria-selected", "true");

    fireEvent.click(screen.getByRole("button", { name: /portao push/i }));
    expect(screen.getByRole("tab", { name: "HLS" })).toBeDisabled();
    expect(screen.getByRole("tab", { name: "MJPEG" })).toHaveAttribute("aria-selected", "true");
    expect(image.getAttribute("src")).toMatch(/^\/cameras\/cam-push\/live\.mjpg\?t=\d+$/);
  });
});
