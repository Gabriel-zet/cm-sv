// @vitest-environment jsdom

import "@testing-library/jest-dom/vitest";
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";
import { LiveView } from "./LiveView";

afterEach(cleanup);

describe("LiveView", () => {
  it("explains when the active camera stream cannot be loaded", () => {
    render(<LiveView active />);
    fireEvent.error(screen.getByTestId("live-player"));

    expect(screen.getByRole("status")).toHaveTextContent("Não foi possível conectar à transmissão ao vivo.");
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
});
