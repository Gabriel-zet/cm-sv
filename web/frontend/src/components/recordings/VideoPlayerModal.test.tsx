// @vitest-environment jsdom

import "@testing-library/jest-dom/vitest";
// @ts-expect-error Node filesystem access is available in Vitest but Node types are excluded from app tsconfig.
import { readFileSync } from "node:fs";
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { VideoPlayerModal } from "./VideoPlayerModal";

const filename = "front door #1.mp4";

let frameCallback: FrameRequestCallback | undefined;
let cancelFrame: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.useFakeTimers();
  frameCallback = undefined;
  cancelFrame = vi.fn();
  vi.stubGlobal(
    "requestAnimationFrame",
    vi.fn((callback: FrameRequestCallback) => {
      frameCallback = callback;
      return 73;
    }),
  );
  vi.stubGlobal("cancelAnimationFrame", cancelFrame);
  vi.spyOn(HTMLMediaElement.prototype, "pause").mockImplementation(() => undefined);
  vi.spyOn(HTMLMediaElement.prototype, "load").mockImplementation(() => undefined);
});

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

function renderModal(onClose = vi.fn()) {
  const view = render(<VideoPlayerModal filename={filename} onClose={onClose} />);
  const player = screen.getByLabelText("Reprodutor de gravação") as HTMLVideoElement;
  const dialog = screen.getByRole("dialog");
  return { ...view, player, dialog, onClose };
}

describe("VideoPlayerModal", () => {
  it("sets an encoded source with native autoplay controls", () => {
    const { player } = renderModal();

    expect(player.getAttribute("src")).toBe(`/stream/${encodeURIComponent(filename)}`);
    expect(player.autoplay).toBe(true);
    expect(player.controls).toBe(true);
  });

  it("opens on the requested animation frame and closes with the configured duration", async () => {
    const closeDuration = "250ms";
    const style = { getPropertyValue: vi.fn(() => closeDuration) } as unknown as CSSStyleDeclaration;
    vi.spyOn(window, "getComputedStyle").mockReturnValue(style);
    const { dialog, onClose, player } = renderModal();

    expect(frameCallback).toBeDefined();
    expect(dialog).not.toHaveClass("is-open");
    act(() => frameCallback?.(16));
    expect(dialog).toHaveClass("is-open");

    fireEvent.click(screen.getByRole("button", { name: "Fechar reprodutor" }));
    expect(style.getPropertyValue).toHaveBeenCalledWith("--modal-close-dur");
    expect(dialog).toHaveClass("is-closing");
    expect(dialog).not.toHaveClass("is-open");
    expect(player.pause).toHaveBeenCalledOnce();

    fireEvent.click(screen.getByRole("button", { name: "Fechar reprodutor" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(249);
    });
    expect(onClose).not.toHaveBeenCalled();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("closes on backdrop clicks but not clicks inside the dialog", async () => {
    const { container, dialog, onClose } = renderModal();
    act(() => frameCallback?.(16));
    const backdrop = container.querySelector(".video-modal-backdrop");
    expect(backdrop).not.toBeNull();

    fireEvent.mouseDown(dialog);
    expect(dialog).not.toHaveClass("is-closing");
    expect(onClose).not.toHaveBeenCalled();

    fireEvent.mouseDown(backdrop!);
    expect(dialog).toHaveClass("is-closing");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(150);
    });
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("closes on Escape", async () => {
    const { dialog, onClose } = renderModal();
    act(() => frameCallback?.(16));

    fireEvent.keyDown(window, { key: "Escape" });
    expect(dialog).toHaveClass("is-closing");
    await act(async () => {
      await vi.advanceTimersByTimeAsync(150);
    });
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("uses the fallback close duration when no CSS duration is available", async () => {
    const onClose = vi.fn();
    renderModal(onClose);
    fireEvent.click(screen.getByRole("button", { name: "Fechar reprodutor" }));

    await act(async () => {
      await vi.advanceTimersByTimeAsync(149);
    });
    expect(onClose).not.toHaveBeenCalled();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(onClose).toHaveBeenCalledOnce();
  });

  it("clears timers and releases the video element on teardown", async () => {
    const clearTimeoutSpy = vi.spyOn(window, "clearTimeout");
    const onClose = vi.fn();
    const { unmount, player } = renderModal(onClose);
    const removeAttributeSpy = vi.spyOn(player, "removeAttribute");

    fireEvent.click(screen.getByRole("button", { name: "Fechar reprodutor" }));
    await act(async () => {
      await vi.advanceTimersByTimeAsync(149);
    });
    expect(onClose).not.toHaveBeenCalled();

    unmount();
    expect(cancelFrame).toHaveBeenCalledWith(73);
    expect(clearTimeoutSpy).toHaveBeenCalled();
    expect(HTMLMediaElement.prototype.pause).toHaveBeenCalled();
    expect(removeAttributeSpy).toHaveBeenCalledWith("src");
    expect(HTMLMediaElement.prototype.load).toHaveBeenCalled();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(onClose).not.toHaveBeenCalled();
  });

  it("keeps the modal transition disabled for reduced-motion users", () => {
    const stylesheet = readFileSync("src/index.css", "utf8");
    const reducedMotionBlock = stylesheet.match(
      /@media\s*\(prefers-reduced-motion:\s*reduce\)[\s\S]*?\.t-modal\s*\{[^}]*\}/,
    )?.[0];

    expect(reducedMotionBlock).toContain("transition: none !important;");
  });

  it("switches between full, top, and bottom camera lenses without restarting playback", () => {
    const { player } = renderModal();
    const stage = screen.getByTestId("video-modal-stage");
    const initialSrc = player.getAttribute("src");

    expect(stage).toHaveAttribute("data-lens", "full");
    expect(screen.getByRole("tab", { name: "Completa" })).toHaveAttribute("aria-selected", "true");

    fireEvent.click(screen.getByRole("tab", { name: "Superior" }));
    expect(stage).toHaveAttribute("data-lens", "top");
    expect(stage).toHaveClass("video-modal-stage--top");
    expect(player).toHaveClass("lens-media--top");
    expect(player.getAttribute("src")).toBe(initialSrc);
    expect(player.pause).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("tab", { name: "Inferior" }));
    expect(stage).toHaveAttribute("data-lens", "bottom");
    expect(stage).toHaveClass("video-modal-stage--bottom");
    expect(player).toHaveClass("lens-media--bottom");
    expect(player.getAttribute("src")).toBe(initialSrc);
    expect(player.pause).not.toHaveBeenCalled();
  });
});
