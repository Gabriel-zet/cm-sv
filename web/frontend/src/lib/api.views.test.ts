import { afterEach, describe, expect, it, vi } from "vitest";
import {
  deleteVideo,
  getLiveHlsUrl,
  getLiveMjpegUrl,
  getRecordings,
  streamUrl,
  wakeComputer,
} from "./api";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("view API helpers", () => {
  it("loads videos for the selected date", async () => {
    const videos = [{ id: 4, filename: "camera one.mp4" }];
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify(videos), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    await expect(getRecordings("2026-11-28")).resolves.toEqual(videos);
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/videos?date=2026-11-28",
      expect.objectContaining({ method: "GET", credentials: "include" }),
    );
  });

  it("normalizes an empty null response to a usable empty list", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response("null", { status: 200 })));

    await expect(getRecordings("2026-11-28")).resolves.toEqual([]);
  });

  it("deletes a video by id", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    await deleteVideo(12);

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/videos/12",
      expect.objectContaining({ method: "DELETE", credentials: "include" }),
    );
  });

  it("posts Wake-on-LAN to the protected endpoint", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    await wakeComputer();

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/wake",
      expect.objectContaining({ method: "POST", credentials: "include" }),
    );
  });

  it("keeps both live stream routes and safely encodes video filenames", () => {
    expect(getLiveMjpegUrl(1234)).toBe("/camera/live.mjpg?t=1234");
    expect(getLiveHlsUrl()).toBe("/camera/live.m3u8");
    expect(streamUrl("front door #1.mp4")).toBe("/stream/front%20door%20%231.mp4");
  });
});
