import { useEffect, useState } from "react";
import { getRecordings } from "@/lib/api";
import type { Video } from "@/types/api";

export type RecordingsStatus = "loading" | "empty" | "error" | "success";

type RecordingsState = {
  status: RecordingsStatus;
  recordings: Video[];
  error: string | null;
};

export function useRecordings(date: string, cameraId?: string) {
  const [reloadKey, setReloadKey] = useState(0);
  const [state, setState] = useState<RecordingsState>({
    status: "loading",
    recordings: [],
    error: null,
  });

  useEffect(() => {
    let active = true;
    setState({ status: "loading", recordings: [], error: null });

    void getRecordings(date, cameraId)
      .then((recordings) => {
        if (!active) return;
        setState({
          status: recordings.length === 0 ? "empty" : "success",
          recordings,
          error: null,
        });
      })
      .catch((error: unknown) => {
        if (!active) return;
        setState({
          status: "error",
          recordings: [],
          error: error instanceof Error ? error.message : "Erro ao carregar as gravações.",
        });
      });

    return () => {
      active = false;
    };
  }, [date, cameraId, reloadKey]);

  return {
    ...state,
    reload: () => setReloadKey((key) => key + 1),
  };
}
