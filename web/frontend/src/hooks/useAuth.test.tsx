// @vitest-environment jsdom

import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { apiFetch } from "../lib/api";
import { useAuth } from "./useAuth";

const statusResponse = () =>
  new Response(
    JSON.stringify({
      camera_online: true,
      live_streaming: false,
      recording: { running: false },
    }),
    { status: 200, headers: { "Content-Type": "application/json" } },
  );

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("useAuth", () => {
  it("moves from checking to authenticated when status succeeds", async () => {
    const fetchMock = vi.fn().mockResolvedValue(statusResponse());
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useAuth());

    expect(result.current.state).toBe("checking");
    await waitFor(() => expect(result.current.state).toBe("authenticated"));
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/status",
      expect.objectContaining({ method: "GET", credentials: "include" }),
    );
  });

  it("moves from checking to anonymous when the initial status is unauthorized", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 401 }));
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useAuth());

    await waitFor(() => expect(result.current.state).toBe("anonymous"));
  });

  it("returns an authenticated session to anonymous after a later protected 401", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(statusResponse())
      .mockResolvedValueOnce(new Response(null, { status: 401 }));
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useAuth());
    await waitFor(() => expect(result.current.state).toBe("authenticated"));

    let response!: Response;
    await act(async () => {
      response = await apiFetch("/api/private");
    });

    expect(response.status).toBe(401);
    await waitFor(() => expect(result.current.state).toBe("anonymous"));
  });

  it("enters authenticated state after a successful login", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(null, { status: 401 }))
      .mockResolvedValueOnce(new Response(null, { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useAuth());
    await waitFor(() => expect(result.current.state).toBe("anonymous"));

    await act(async () => {
      await result.current.login("camera-admin", "secret");
    });

    expect(result.current.state).toBe("authenticated");
    expect(fetchMock).toHaveBeenNthCalledWith(
      2,
      "/api/login",
      expect.objectContaining({ method: "POST", credentials: "include" }),
    );
  });

  it("clears authenticated state before the logout request settles", async () => {
    let resolveLogout!: (response: Response) => void;
    const pendingLogout = new Promise<Response>((resolve) => {
      resolveLogout = resolve;
    });
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(statusResponse())
      .mockReturnValueOnce(pendingLogout);
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useAuth());
    await waitFor(() => expect(result.current.state).toBe("authenticated"));

    let logoutPromise!: Promise<void>;
    act(() => {
      logoutPromise = result.current.logout();
    });

    expect(result.current.state).toBe("anonymous");
    expect(fetchMock).toHaveBeenNthCalledWith(
      2,
      "/api/logout",
      expect.objectContaining({ method: "POST", credentials: "include" }),
    );

    await act(async () => {
      resolveLogout(new Response(null, { status: 200 }));
      await logoutPromise;
    });
    expect(result.current.state).toBe("anonymous");
  });

  it("keeps the session anonymous when logout fails", async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(statusResponse())
      .mockResolvedValueOnce(new Response(null, { status: 503 }));
    vi.stubGlobal("fetch", fetchMock);

    const { result } = renderHook(() => useAuth());
    await waitFor(() => expect(result.current.state).toBe("authenticated"));

    await act(async () => {
      await result.current.logout();
    });

    expect(result.current.state).toBe("anonymous");
  });
});
