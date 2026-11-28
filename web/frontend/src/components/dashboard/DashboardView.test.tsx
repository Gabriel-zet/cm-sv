// @vitest-environment jsdom

import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { DashboardView } from "./DashboardView";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("DashboardView", () => {
  it("posts Wake-on-LAN, prevents duplicate submissions, and reports the result", async () => {
    let resolveWake!: (response: Response) => void;
    const pending = new Promise<Response>((resolve) => {
      resolveWake = resolve;
    });
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ camera_online: true, recording: { running: false } }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      )
      .mockReturnValueOnce(pending);
    vi.stubGlobal("fetch", fetchMock);
    render(<DashboardView />);

    const wakeButton = await screen.findByRole("button", { name: /acordar computador/i });
    fireEvent.click(wakeButton);
    expect(wakeButton).toBeDisabled();
    fireEvent.click(wakeButton);
    expect(fetchMock).toHaveBeenCalledTimes(2);

    resolveWake(new Response(null, { status: 200 }));
    expect(await screen.findByRole("status")).toHaveTextContent("Solicitação de Wake-on-LAN enviada.");
    expect(fetchMock.mock.calls[1]?.[0]).toBe("/api/wake");
    expect(fetchMock.mock.calls[1]?.[1]).toEqual(
      expect.objectContaining({ method: "POST" }),
    );
  });
});
