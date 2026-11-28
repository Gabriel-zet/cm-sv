// @vitest-environment jsdom

import "@testing-library/jest-dom/vitest";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { OptionalGradientWaves } from "./OptionalGradientWaves";

vi.mock("./GradientWaves", () => ({
  default: () => <div data-testid="gradient-waves" />,
}));

describe("OptionalGradientWaves", () => {
  let prefersReducedMotion = false;

  beforeEach(() => {
    prefersReducedMotion = false;
    vi.stubGlobal(
      "matchMedia",
      vi.fn((media: string) => ({
        matches: media === "(prefers-reduced-motion: reduce)" && prefersReducedMotion,
        media,
        onchange: null,
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    );
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("does not render when disabled", () => {
    render(<OptionalGradientWaves enabled={false} />);

    expect(screen.queryByTestId("gradient-waves")).not.toBeInTheDocument();
  });

  it("does not render when reduced motion is preferred", () => {
    prefersReducedMotion = true;
    render(<OptionalGradientWaves />);

    expect(screen.queryByTestId("gradient-waves")).not.toBeInTheDocument();
  });

  it("renders when enabled and reduced motion is not preferred", () => {
    render(<OptionalGradientWaves />);

    expect(screen.getByTestId("gradient-waves")).toBeInTheDocument();
  });
});
