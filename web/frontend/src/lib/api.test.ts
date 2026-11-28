import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, apiFetch, getStatus, login, logout } from "./api";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("API client", () => {
  it("logs in with the expected endpoint, method, and credentials", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    await login("camera-admin", "secret");

    expect(fetchMock).toHaveBeenCalledOnce();
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/login",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({ username: "camera-admin", password: "secret" }),
        credentials: "include",
      }),
    );
  });

  it("propagates the API error message when login fails", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ error: "Usuário ou senha inválidos" }), {
          status: 401,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );

    await expect(login("camera-admin", "wrong")).rejects.toThrow(
      "Usuário ou senha inválidos",
    );
  });

  it("adds JSON request headers while preserving caller headers", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    await apiFetch("/api/example", {
      method: "POST",
      body: JSON.stringify({ enabled: true }),
      headers: { "X-Request-ID": "request-123" },
    });

    const [, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    const headers = new Headers(init.headers);

    expect(headers.get("Accept")).toBe("application/json");
    expect(headers.get("Content-Type")).toBe("application/json");
    expect(headers.get("X-Request-ID")).toBe("request-123");
  });

  it("returns 401 responses to the caller for authentication handling", async () => {
    const unauthorized = new Response(null, { status: 401 });
    const fetchMock = vi.fn().mockResolvedValue(unauthorized);
    vi.stubGlobal("fetch", fetchMock);

    const response = await apiFetch("/api/status");

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/status",
      expect.objectContaining({ method: "GET", credentials: "include" }),
    );
    expect(response).toBe(unauthorized);
    expect(response.status).toBe(401);
  });

  it("gets status from the protected GET route and returns its payload", async () => {
    const status = {
      camera_online: true,
      live_streaming: false,
      recording: { running: true },
    };
    const fetchMock = vi.fn().mockResolvedValue(
      new Response(JSON.stringify(status), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      }),
    );
    vi.stubGlobal("fetch", fetchMock);

    await expect(getStatus()).resolves.toEqual(status);
    expect(fetchMock).toHaveBeenCalledWith(
      "/api/status",
      expect.objectContaining({ method: "GET", credentials: "include" }),
    );
  });

  it("preserves status errors from getStatus", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(null, { status: 401 })));

    await expect(getStatus()).rejects.toMatchObject({
      name: "ApiError",
      status: 401,
    });
  });

  it("posts logout to the expected route with cookie credentials", async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: 200 }));
    vi.stubGlobal("fetch", fetchMock);

    await logout();

    expect(fetchMock).toHaveBeenCalledWith(
      "/api/logout",
      expect.objectContaining({ method: "POST", credentials: "include" }),
    );
  });

  it("throws ApiError when logout fails", async () => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(null, { status: 503 })));

    const request = logout();
    await expect(request).rejects.toBeInstanceOf(ApiError);
    await expect(request).rejects.toMatchObject({ status: 503 });
  });
});
