import { useEffect, useMemo, useState } from "react";
import { HardDrive, Save } from "lucide-react";
import {
  ApiError,
  getCameras,
  getStorageSettings,
  updateCameraSettings,
  updateStorageSettings,
} from "@/lib/api";
import type { CameraSummary, StorageSettings } from "@/types/api";

type CamerasSettingsViewProps = {
  onCamerasUpdated?: () => void;
};

type CameraDraft = {
  name: string;
  enabled: boolean;
  quota_pct: number;
  segment_minutes: number;
  offline_after_seconds: number;
};

function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unitIndex = 0;
  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024;
    unitIndex += 1;
  }
  return `${value.toFixed(1)} ${units[unitIndex]}`;
}

function errorMessage(error: unknown, fallback: string): string {
  return error instanceof ApiError || error instanceof Error ? error.message : fallback;
}

function buildDrafts(list: CameraSummary[]): Record<string, CameraDraft> {
  const next: Record<string, CameraDraft> = {};
  for (const cam of list) {
    next[cam.id] = {
      name: cam.name,
      enabled: cam.enabled,
      quota_pct: cam.quota_pct,
      segment_minutes: cam.segment_minutes,
      offline_after_seconds: cam.offline_after_seconds,
    };
  }
  return next;
}

export function CamerasSettingsView({ onCamerasUpdated }: CamerasSettingsViewProps) {
  const [cameras, setCameras] = useState<CameraSummary[]>([]);
  const [drafts, setDrafts] = useState<Record<string, CameraDraft>>({});
  const [storage, setStorage] = useState<StorageSettings>({ max_usage: 50, target_low: 40 });
  const [loading, setLoading] = useState(true);
  const [savingCameraId, setSavingCameraId] = useState<string | null>(null);
  const [savingStorage, setSavingStorage] = useState(false);
  const [statusMessage, setStatusMessage] = useState<string | null>(null);
  const [errorMessageText, setErrorMessageText] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    setLoading(true);
    void Promise.all([getCameras(), getStorageSettings()])
      .then(([camList, storageCfg]) => {
        if (!active) return;
        setCameras(camList);
        setDrafts(buildDrafts(camList));
        setStorage({
          max_usage: storageCfg.max_usage,
          target_low: storageCfg.target_low,
        });
        setErrorMessageText(null);
      })
      .catch((err: unknown) => {
        if (!active) return;
        setErrorMessageText(errorMessage(err, "Erro ao carregar configurações."));
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
    };
  }, []);

  const totalQuotaPct = useMemo(
    () =>
      cameras.reduce((acc, cam) => {
        const draft = drafts[cam.id];
        const q = draft ? draft.quota_pct : cam.quota_pct;
        return acc + (Number.isFinite(q) ? q : 0);
      }, 0),
    [cameras, drafts],
  );

  function updateDraft(id: string, patch: Partial<CameraDraft>) {
    setDrafts((prev) => {
      const current = prev[id];
      if (!current) return prev;
      return {
        ...prev,
        [id]: { ...current, ...patch },
      };
    });
  }

  async function handleSaveStorage() {
    setStatusMessage(null);
    setErrorMessageText(null);

    if (storage.target_low >= storage.max_usage) {
      setErrorMessageText("O limite alvo (target_low) deve ser menor que o limite de início da limpeza.");
      return;
    }

    setSavingStorage(true);
    try {
      const saved = await updateStorageSettings(storage);
      setStorage({ max_usage: saved.max_usage, target_low: saved.target_low });
      setStatusMessage("Limites de armazenamento salvos.");
    } catch (err) {
      setErrorMessageText(errorMessage(err, "Não foi possível salvar os limites de armazenamento."));
    } finally {
      setSavingStorage(false);
    }
  }

  async function handleSaveCamera(cam: CameraSummary) {
    const draft = drafts[cam.id];
    if (!draft) return;

    setStatusMessage(null);
    setErrorMessageText(null);

    if (!draft.name.trim()) {
      setErrorMessageText("O nome da câmera não pode ficar vazio.");
      return;
    }
    if (totalQuotaPct > 100.0001) {
      setErrorMessageText(`A soma das cotas garantidas (${totalQuotaPct.toFixed(1)}%) excede 100%.`);
      return;
    }

    setSavingCameraId(cam.id);
    try {
      const updated = await updateCameraSettings(cam.id, {
        name: draft.name.trim(),
        enabled: draft.enabled,
        quota_pct: draft.quota_pct,
        segment_minutes: draft.segment_minutes,
        offline_after_seconds: draft.offline_after_seconds,
      });
      setCameras((prev) =>
        prev.map((item) =>
          item.id === cam.id
            ? {
                ...item,
                name: updated.name,
                enabled: updated.enabled,
                quota_pct: updated.quota_pct,
                segment_minutes: updated.segment_minutes,
                offline_after_seconds: updated.offline_after_seconds,
              }
            : item,
        ),
      );
      updateDraft(cam.id, {
        name: updated.name,
        enabled: updated.enabled,
        quota_pct: updated.quota_pct,
        segment_minutes: updated.segment_minutes,
        offline_after_seconds: updated.offline_after_seconds,
      });
      setStatusMessage(`Configurações da câmera “${updated.name}” salvas.`);
      onCamerasUpdated?.();
    } catch (err) {
      setErrorMessageText(errorMessage(err, "Não foi possível salvar as configurações da câmera."));
    } finally {
      setSavingCameraId(null);
    }
  }

  return (
    <div className="cameras-settings-view">
      <div className="settings-header">
        <p className="dashboard-intro">
          Gerencie câmeras locais e remotas, cotas garantidas de disco e limites de retenção.
        </p>
        <p className={`quota-summary${totalQuotaPct > 100.0001 ? " is-over" : ""}`}>
          Soma das cotas garantidas: <strong>{totalQuotaPct.toFixed(1)}% / 100%</strong>
        </p>
      </div>

      {loading && (
        <p aria-live="polite" className="view-feedback" role="status">
          Carregando configurações das câmeras…
        </p>
      )}
      {errorMessageText && (
        <p className="view-feedback view-feedback--error" role="alert">
          {errorMessageText}
        </p>
      )}
      {statusMessage && (
        <p aria-live="polite" className="view-feedback view-feedback--success" role="status">
          {statusMessage}
        </p>
      )}

      <section aria-label="Retenção global de disco" className="settings-panel">
        <div className="settings-panel-header">
          <div className="settings-panel-title">
            <HardDrive aria-hidden="true" size={16} />
            <h2>Retenção global de disco</h2>
          </div>
          <button
            className="settings-save-button"
            disabled={savingStorage || loading}
            onClick={() => void handleSaveStorage()}
            type="button"
          >
            <Save aria-hidden="true" size={15} />
            <span>{savingStorage ? "Salvando…" : "Salvar retenção"}</span>
          </button>
        </div>
        <div className="settings-grid settings-grid--two">
          <label className="settings-field">
            <span>Iniciar limpeza em (%)</span>
            <input
              max={99}
              min={2}
              onChange={(event) => {
                const value = Number(event.currentTarget.value);
                setStorage((prev) => ({ ...prev, max_usage: value }));
              }}
              type="number"
              value={storage.max_usage}
            />
          </label>
          <label className="settings-field">
            <span>Reduzir uso até (%)</span>
            <input
              max={98}
              min={1}
              onChange={(event) => {
                const value = Number(event.currentTarget.value);
                setStorage((prev) => ({ ...prev, target_low: value }));
              }}
              type="number"
              value={storage.target_low}
            />
          </label>
        </div>
      </section>

      <div className="camera-settings-list">
        {cameras.map((cam) => {
          const draft = drafts[cam.id];
          if (!draft) return null;
          const isPush = cam.mode === "push_ingest";

          return (
            <article className="settings-panel camera-settings-card" key={cam.id}>
              <div className="settings-panel-header">
                <div className="camera-card-heading">
                  <div className="camera-card-badges">
                    <span className="mode-badge">{isPush ? "Remota Push" : "Local RTSP"}</span>
                    <span className={`state-badge${cam.online ? " is-online" : ""}`}>
                      {cam.online ? "Online" : "Offline"}
                    </span>
                    <span className="usage-badge">{formatBytes(cam.used_bytes)} gravados</span>
                  </div>
                  <p className="camera-id-subtitle">ID: {cam.id}</p>
                  {cam.telemetry && (
                    <p className="camera-telemetry">
                      Fila: {cam.telemetry.queue_depth ?? 0}
                      {cam.telemetry.battery_pct !== undefined && ` · Bateria: ${cam.telemetry.battery_pct}%`}
                      {cam.telemetry.source_info && ` · ${cam.telemetry.source_info}`}
                    </p>
                  )}
                </div>
                <button
                  className="settings-save-button"
                  disabled={savingCameraId === cam.id}
                  onClick={() => void handleSaveCamera(cam)}
                  type="button"
                >
                  <Save aria-hidden="true" size={15} />
                  <span>{savingCameraId === cam.id ? "Salvando…" : `Salvar ${draft.name || cam.id}`}</span>
                </button>
              </div>

              <div className="settings-grid">
                <label className="settings-field">
                  <span>Nome</span>
                  <input
                    aria-label={`Nome de ${cam.name}`}
                    onChange={(event) => updateDraft(cam.id, { name: event.currentTarget.value })}
                    type="text"
                    value={draft.name}
                  />
                </label>

                <label className="settings-field">
                  <span>Cota garantida (%)</span>
                  <input
                    aria-label={`Cota garantida (%) de ${cam.name}`}
                    max={100}
                    min={0}
                    onChange={(event) =>
                      updateDraft(cam.id, { quota_pct: Number(event.currentTarget.value) })
                    }
                    step="1"
                    type="number"
                    value={draft.quota_pct}
                  />
                </label>

                <label className="settings-field">
                  <span>Segmento (min)</span>
                  <input
                    aria-label={`Segmento (min) de ${cam.name}`}
                    max={1440}
                    min={1}
                    onChange={(event) =>
                      updateDraft(cam.id, { segment_minutes: Number(event.currentTarget.value) })
                    }
                    type="number"
                    value={draft.segment_minutes}
                  />
                </label>

                <label className="settings-field">
                  <span>Timeout offline (s)</span>
                  <input
                    aria-label={`Timeout offline (s) de ${cam.name}`}
                    max={86400}
                    min={5}
                    onChange={(event) =>
                      updateDraft(cam.id, { offline_after_seconds: Number(event.currentTarget.value) })
                    }
                    type="number"
                    value={draft.offline_after_seconds}
                  />
                </label>

                <label className="settings-toggle">
                  <input
                    aria-label={`Ativa em ${cam.name}`}
                    checked={draft.enabled}
                    onChange={(event) => updateDraft(cam.id, { enabled: event.currentTarget.checked })}
                    type="checkbox"
                  />
                  <span>Câmera ativa</span>
                </label>
              </div>
            </article>
          );
        })}
      </div>
    </div>
  );
}
