import { useEffect, useRef, useState } from "react";
import { ApiError, getStatus } from "@/lib/api";
import type { StatusResponse } from "@/types/api";

const POLL_INTERVAL_MS = 5000;

type DashboardState = {
  data: StatusResponse | null;
  loading: boolean;
  error: string | null;
};

export function useDashboard() {
  const [state, setState] = useState<DashboardState>({
    data: null,
    loading: true,
    error: null,
  });
  const mounted = useRef(false);
  const pollingEnabled = useRef(false);
  const requestInFlight = useRef(false);
  const interval = useRef<ReturnType<typeof setInterval> | null>(null);

  useEffect(() => {
    let active = true;
    mounted.current = true;
    pollingEnabled.current = true;

    const refresh = async () => {
      if (!active || !mounted.current || !pollingEnabled.current || requestInFlight.current) return;
      requestInFlight.current = true;

      try {
        const data = await getStatus();
        if (active && mounted.current && pollingEnabled.current) {
          setState({ data, loading: false, error: null });
        }
      } catch (error) {
        if (error instanceof ApiError && error.status === 401) {
          if (!active) return;
          pollingEnabled.current = false;
          if (interval.current !== null) clearInterval(interval.current);
          interval.current = null;
          return;
        }
        if (active && mounted.current && pollingEnabled.current) {
          setState((current) => ({
            ...current,
            loading: false,
            error: error instanceof Error ? error.message : "Não foi possível carregar o painel.",
          }));
        }
      } finally {
        requestInFlight.current = false;
      }
    };

    void refresh();
    interval.current = setInterval(() => void refresh(), POLL_INTERVAL_MS);

    return () => {
      active = false;
      mounted.current = false;
      pollingEnabled.current = false;
      if (interval.current !== null) clearInterval(interval.current);
      interval.current = null;
    };
  }, []);

  return state;
}
