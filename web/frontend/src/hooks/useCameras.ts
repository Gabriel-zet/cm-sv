import { useEffect, useState } from "react";
import { getCameras } from "@/lib/api";
import type { CameraSummary } from "@/types/api";

export function useCameras() {
  const [cameras, setCameras] = useState<CameraSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    let active = true;
    setLoading(true);

    void getCameras()
      .then((list) => {
        if (!active) return;
        setCameras(list);
        setError(null);
      })
      .catch((err: unknown) => {
        if (!active) return;
        setError(err instanceof Error ? err.message : "Erro ao carregar câmeras.");
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
    };
  }, [reloadKey]);

  return {
    cameras,
    loading,
    error,
    reload: () => setReloadKey((key) => key + 1),
  };
}
