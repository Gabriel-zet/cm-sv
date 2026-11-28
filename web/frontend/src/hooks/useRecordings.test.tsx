// @vitest-environment jsdom

import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { useRecordings } from "./useRecordings";

const video = {
  id: 8,
  filename: "front door.mp4",
  created_at: "2026-11-28T15:00:00Z",
  duration_seconds: 45,
  size_bytes: 4096,
  status: "complete",
};

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("useRecordings", () => {
  it("loads recordings using the selected date and exposes data", async () => {
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify([video]), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useRecordings("2026-11-28"));

    await waitFor(() => expect(result.current.status).toBe("success"));
    expect(result.current.recordings).toEqual([video]);
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/videos?date=2026-11-28",
      expect.objectContaining({ method: "GET" }),
    );
  });

  it("exposes empty and error states", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response("[]", { status: 200 }))
      .mockResolvedValueOnce(new Response(null, { status: 503 }));
    vi.stubGlobal("fetch", fetchMock);

    const { result, rerender } = renderHook(({ date }) => useRecordings(date), {
      initialProps: { date: "2026-11-28" },
    });

    await waitFor(() => expect(result.current.status).toBe("empty"));
    rerender({ date: "2026-11-27" });
    await act(async () => {
      await Promise.resolve();
    });
    await waitFor(() => expect(result.current.status).toBe("error"));
  });
});
