// @vitest-environment jsdom

import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useDashboard } from "./useDashboard";

const statusResponse = () =>
  new Response(
    JSON.stringify({
      camera_online: true,
      live_streaming: false,
      recording: { running: true },
    }),
    { status: 200, headers: { "Content-Type": "application/json" } },
  );

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("useDashboard", () => {
  it("polls status every five seconds and clears polling on unmount", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockResolvedValue(statusResponse());
    vi.stubGlobal("fetch", fetchMock);

    const { result, unmount } = renderHook(() => useDashboard());

    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(result.current.data?.camera_online).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(fetchMock).toHaveBeenCalledTimes(2);

    unmount();
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10000);
    });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("skips a polling tick while a status request is still in flight", async () => {
    vi.useFakeTimers();
    let resolveStatus!: (response: Response) => void;
    const pendingStatus = new Promise<Response>((resolve) => {
      resolveStatus = resolve;
    });
    const fetchMock = vi
      .fn()
      .mockImplementationOnce(() => pendingStatus)
      .mockImplementation(() => Promise.resolve(statusResponse()));
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useDashboard());
    expect(fetchMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(5000);
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      resolveStatus(statusResponse());
      await pendingStatus;
      await Promise.resolve();
      await Promise.resolve();
    });
    expect(result.current.data?.camera_online).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1);

    await act(async () => {
      await vi.advanceTimersByTimeAsync(4999);
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("stops polling when the session receives a 401", async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 401 }));
    vi.stubGlobal("fetch", fetchMock);

    renderHook(() => useDashboard());
    await act(async () => {
      await Promise.resolve();
      await Promise.resolve();
    });
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15000);
    });

    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
