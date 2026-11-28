// @vitest-environment jsdom

import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppShell } from "./AppShell";

vi.mock("@/components/GradientWaves", () => ({
  default: () => <div aria-hidden="true" />,
}));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("AppShell views", () => {
  it("starts live video only on the live tab and clears it when navigating away", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(
        new Response(JSON.stringify({ camera_online: true, recording: { running: false } }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        }),
      ),
    );
    render(<AppShell onLogout={() => undefined} />);

    fireEvent.click(screen.getByRole("tab", { name: /ao vivo/i }));
    const image = await screen.findByTestId("live-player");
    expect(image.getAttribute("src")).toMatch(/^\/camera\/live\.mjpg\?t=\d+$/);

    fireEvent.click(screen.getByRole("tab", { name: /dashboard/i }));
    expect(image).not.toHaveAttribute("src");
    expect(screen.queryByTestId("live-player")).not.toBeInTheDocument();
  });
});
