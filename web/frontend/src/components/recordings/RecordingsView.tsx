import { useState } from "react";
import { CalendarDays, ChevronLeft, ChevronRight, Download, Play, Trash2 } from "lucide-react";
import { ApiError, deleteVideo, streamUrl } from "@/lib/api";
import { useRecordings } from "@/hooks/useRecordings";
import { VideoPlayerModal } from "@/components/recordings/VideoPlayerModal";
import type { CameraSummary, Video } from "@/types/api";

type RecordingsViewProps = {
  cameras?: CameraSummary[];
};

function dateString(date: Date): string {
  const year = date.getFullYear();
  const month = String(date.getMonth() + 1).padStart(2, "0");
  const day = String(date.getDate()).padStart(2, "0");
  return `${year}-${month}-${day}`;
}

function shiftDate(value: string, days: number): string {
  const date = new Date(`${value}T00:00:00`);
  date.setDate(date.getDate() + days);
  return dateString(date);
}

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

function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return "0 s";
  const minutes = Math.floor(seconds / 60);
  const remainder = seconds % 60;
  return minutes > 0 ? `${minutes} min ${remainder} s` : `${remainder} s`;
}

function formatTime(createdAt: string): string {
  const date = new Date(createdAt);
  return Number.isNaN(date.getTime()) ? "Horário indisponível" : date.toLocaleTimeString("pt-BR");
}

function errorMessage(error: unknown): string {
  return error instanceof ApiError || error instanceof Error
    ? error.message
    : "Não foi possível concluir a operação.";
}

export function RecordingsView({ cameras }: RecordingsViewProps) {
  const [selectedDate, setSelectedDate] = useState(() => dateString(new Date()));
  const [selectedCameraId, setSelectedCameraId] = useState("");
  const [selectedVideo, setSelectedVideo] = useState<Video | null>(null);
  const [deletingId, setDeletingId] = useState<number | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);

  const hasMultiCameras = Boolean(cameras && cameras.length > 1);
  const effectiveCameraId = hasMultiCameras && selectedCameraId ? selectedCameraId : undefined;
  const recordings = useRecordings(selectedDate, effectiveCameraId);

  async function handleDelete(video: Video) {
    if (!window.confirm(`Excluir permanentemente a gravação “${video.filename}”?`)) return;

    setDeletingId(video.id);
    setActionError(null);
    try {
      await deleteVideo(video.id);
      recordings.reload();
    } catch (error) {
      setActionError(errorMessage(error));
    } finally {
      setDeletingId(null);
    }
  }

  return (
    <div className="recordings-view">
      <div className="recordings-toolbar">
        <p className="dashboard-intro">Consulte e gerencie as gravações salvas.</p>
        <div className="recordings-filters">
          {hasMultiCameras && cameras && (
            <label className="camera-filter-label">
              <span className="sr-only">Filtrar por câmera</span>
              <select
                aria-label="Filtrar por câmera"
                className="camera-filter-select"
                onChange={(event) => setSelectedCameraId(event.currentTarget.value)}
                value={selectedCameraId}
              >
                <option value="">Todas as câmeras</option>
                {cameras.map((cam) => (
                  <option key={cam.id} value={cam.id}>
                    {cam.name}
                  </option>
                ))}
              </select>
            </label>
          )}
          <div aria-label="Navegação por data" className="date-navigation">
            <button
              aria-label="Dia anterior"
              className="icon-button"
              onClick={() => setSelectedDate((date) => shiftDate(date, -1))}
              type="button"
            >
              <ChevronLeft aria-hidden="true" size={17} />
            </button>
            <label className="date-picker-label">
              <CalendarDays aria-hidden="true" size={16} />
              <span className="sr-only">Data das gravações</span>
              <input
                aria-label="Data das gravações"
                onChange={(event) => {
                  if (event.currentTarget.value) setSelectedDate(event.currentTarget.value);
                }}
                type="date"
                value={selectedDate}
              />
            </label>
            <button
              aria-label="Próximo dia"
              className="icon-button"
              onClick={() => setSelectedDate((date) => shiftDate(date, 1))}
              type="button"
            >
              <ChevronRight aria-hidden="true" size={17} />
            </button>
            <button
              className="date-today-button"
              onClick={() => setSelectedDate(dateString(new Date()))}
              type="button"
            >
              Hoje
            </button>
          </div>
        </div>
      </div>

      {actionError && <p className="view-feedback view-feedback--error" role="alert">{actionError}</p>}
      <section aria-label="Gravações" className="recordings-list" aria-busy={recordings.status === "loading"}>
        {recordings.status === "loading" && (
          <p aria-live="polite" className="recordings-state" role="status">Carregando gravações…</p>
        )}
        {recordings.status === "empty" && (
          <p className="recordings-state">Nenhuma gravação encontrada para esta data.</p>
        )}
        {recordings.status === "error" && (
          <p className="recordings-state recordings-state--error" role="alert">
            {recordings.error ?? "Erro ao carregar as gravações."}
          </p>
        )}
        {recordings.status === "success" && recordings.recordings.map((video) => (
          <article className="recording-row" key={video.id}>
            <div className="recording-info">
              <p className="recording-name">{video.filename}</p>
              <p className="recording-meta">
                {video.camera_id && (
                  <>
                    <span className="camera-tag">{video.camera_id}</span>
                    <span aria-hidden="true">·</span>{" "}
                  </>
                )}
                {formatTime(video.created_at)} <span aria-hidden="true">·</span> {formatBytes(video.size_bytes)}
                <span aria-hidden="true">·</span> {formatDuration(video.duration_seconds)}
              </p>
            </div>
            <div className="recording-actions">
              <button
                className="recording-action recording-action--primary"
                onClick={() => setSelectedVideo(video)}
                type="button"
              >
                <Play aria-hidden="true" size={15} />
                Assistir
              </button>
              <a
                className="recording-action"
                download={video.filename}
                href={streamUrl(video.filename)}
              >
                <Download aria-hidden="true" size={15} />
                Baixar
              </a>
              <button
                className="recording-action recording-action--danger"
                disabled={deletingId === video.id}
                onClick={() => void handleDelete(video)}
                type="button"
              >
                <Trash2 aria-hidden="true" size={15} />
                {deletingId === video.id ? "Excluindo…" : "Excluir"}
              </button>
            </div>
          </article>
        ))}
      </section>

      {selectedVideo && (
        <VideoPlayerModal
          filename={selectedVideo.filename}
          onClose={() => setSelectedVideo(null)}
        />
      )}
    </div>
  );
}
