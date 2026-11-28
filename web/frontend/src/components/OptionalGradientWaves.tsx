import { useEffect, useState } from "react";
import GradientWaves, { type GradientWavesProps } from "./GradientWaves";

const REDUCED_MOTION_QUERY = "(prefers-reduced-motion: reduce)";

interface OptionalGradientWavesProps extends GradientWavesProps {
  enabled?: boolean;
}

function usePrefersReducedMotion() {
  const [prefersReducedMotion, setPrefersReducedMotion] = useState(
    () =>
      typeof window === "undefined" ||
      (window.matchMedia?.(REDUCED_MOTION_QUERY).matches ?? false),
  );

  useEffect(() => {
    const mediaQuery = window.matchMedia(REDUCED_MOTION_QUERY);
    const updatePreference = () => setPrefersReducedMotion(mediaQuery.matches);

    updatePreference();
    mediaQuery.addEventListener("change", updatePreference);
    return () => mediaQuery.removeEventListener("change", updatePreference);
  }, []);

  return prefersReducedMotion;
}

export function OptionalGradientWaves({
  enabled = true,
  ...props
}: OptionalGradientWavesProps) {
  const prefersReducedMotion = usePrefersReducedMotion();

  if (!enabled || prefersReducedMotion) return null;

  return <GradientWaves {...props} />;
}
