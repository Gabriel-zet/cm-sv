import { useEffect, useRef, useState } from "react";
import {
  Activity,
  Camera,
  Clock3,
  HardDrive,
  MemoryStick,
  Power,
  Video,
} from "lucide-react";
import { ApiError, wakeComputer } from "@/lib/api";
import { useDashboard } from "@/hooks/useDashboard";
import { StatusCard } from "@/components/dashboard/StatusCard";
import type { ByteUsage } from "@/types/api";

function formatBytes(bytes: number | undefined): string {
  if (bytes === undefined || !Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unitIndex = 0;
  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024;
    unitIndex += 1;
  }
  return `${value.toFixed(1)} ${units[unitIndex]}`;
}

function formatPercent(value: number | undefined): string {
  return value === undefined || !Number.isFinite(value) ? "Indisponível" : `${value.toFixed(1)}%`;
}

function usageDetail(usage: ByteUsage): string {
  return `${formatBytes(usage.used_bytes)} usados de ${formatBytes(usage.total_bytes)}`;
}

function cleanupLabel(seconds: number | undefined): string {
  if (seconds === undefined || seconds <= 0) return "Em breve";
  if (seconds < 60) return "Menos de 1 min";
  const days = Math.floor(seconds / 86400);
  const hours = Math.floor((seconds % 86400) / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  if (days > 0) return `Em ~${days} d ${hours} h`;
  if (hours > 0) return `Em ~${hours} h ${minutes} min`;
  return `Em ~${minutes} min`;
}

function formatDate(value: string | undefined): string {
  if (!value) return "";
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "" : date.toLocaleString("pt-BR");
}

export function DashboardView() {
  const { data, loading, error } = useDashboard();
  const [wakePending, setWakePending] = useState(false);
  const [wakeMessage, setWakeMessage] = useState<string | null>(null);
  const [wakeError, setWakeError] = useState(false);
  const mounted = useRef(false);
  const wakeInFlight = useRef(false);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
    };
  }, []);

  async function handleWake() {
    if (wakeInFlight.current) return;
    wakeInFlight.current = true;
    setWakePending(true);
    setWakeMessage(null);
    setWakeError(false);
    try {
      await wakeComputer();
      if (mounted.current) setWakeMessage("Solicitação de Wake-on-LAN enviada.");
    } catch (requestError) {
      if (!mounted.current) return;
      setWakeError(true);
      setWakeMessage(
        requestError instanceof ApiError || requestError instanceof Error
          ? requestError.message
          : "Falha ao acordar o computador.",
      );
    } finally {
      wakeInFlight.current = false;
      if (mounted.current) setWakePending(false);
    }
  }

  const disk = data?.disk_usage;
  const memory = data?.memory_usage;
  const cpu = data?.cpu_usage;
  const cleanup = data?.cleanup_estimate;
  const latest = data?.latest_video;
  const recording = data?.recording?.running ?? false;

  return (
    <div className="dashboard-view">
      <div className="dashboard-toolbar">
        <p className="dashboard-intro">Status atual do sistema de gravação.</p>
        <button
          className="wake-button"
          disabled={wakePending}
          onClick={() => void handleWake()}
          type="button"
        >
          <Power aria-hidden="true" size={16} />
          <span>{wakePending ? "Enviando…" : "Acordar computador"}</span>
        </button>
      </div>

      {loading && !data && (
        <p aria-live="polite" className="view-feedback" role="status">
          Carregando status do sistema…
        </p>
      )}
      {error && (
        <p className="view-feedback view-feedback--error" role="alert">
          {data ? `Não foi possível atualizar o status: ${error}` : error}
        </p>
      )}
      {wakeMessage && (
        <p
          aria-live="polite"
          className={`view-feedback${wakeError ? " view-feedback--error" : " view-feedback--success"}`}
          role="status"
        >
          {wakeMessage}
        </p>
      )}

      <div className="status-grid">
        <StatusCard
          detail={data?.camera_online ? "A câmera está respondendo" : "Sem resposta da câmera"}
          icon={<Camera size={17} />}
          title="Câmera"
          tone={data?.camera_online ? "good" : data ? "danger" : "neutral"}
          value={data ? (data.camera_online ? "Online" : "Offline") : "—"}
        />
        <StatusCard
          detail={data?.live_streaming ? "Transmissão ao vivo em andamento" : "Sem transmissão ao vivo"}
          icon={<Video size={17} />}
          title="Gravação"
          tone={recording ? "warning" : "neutral"}
          value={recording ? "Gravando" : data ? "Parada" : "—"}
        />
        <StatusCard
          detail={disk ? usageDetail(disk) : "Uso de disco indisponível"}
          icon={<HardDrive size={17} />}
          progress={disk?.used_pct === undefined ? undefined : { value: disk.used_pct, label: "Uso do disco" }}
          title="Disco"
          tone={disk && (disk.used_pct ?? 0) > 85 ? "danger" : "neutral"}
          value={disk ? formatPercent(disk.used_pct) : "Indisponível"}
        />
        <StatusCard
          detail={memory?.available ? usageDetail(memory) : "Memória indisponível"}
          icon={<MemoryStick size={17} />}
          progress={memory?.available && memory.used_pct !== undefined
            ? { value: memory.used_pct, label: "Uso da memória RAM" }
            : undefined}
          title="RAM"
          tone={memory?.available && (memory.used_pct ?? 0) > 85 ? "warning" : "neutral"}
          value={memory?.available ? formatPercent(memory.used_pct) : "Indisponível"}
        />
        <StatusCard
          detail={cpu?.available ? "Uso atual do processador" : "Aguardando leitura do processador"}
          icon={<Activity size={17} />}
          title="CPU"
          value={cpu?.available ? formatPercent(cpu.used_pct) : "Calculando…"}
        />
        <StatusCard
          detail={cleanup?.available ? "Estimativa de limpeza automática" : cleanup?.message ?? "Estimativa indisponível"}
          icon={<Clock3 size={17} />}
          title="Próxima limpeza"
          value={cleanup?.available ? cleanupLabel(cleanup.seconds_until) : "Indisponível"}
        />
        <StatusCard
          className="status-card--latest"
          detail={latest ? formatDate(latest.created_at) : "Nenhuma gravação disponível"}
          icon={<Video size={17} />}
          title="Última gravação"
          value={latest?.filename ?? "Nenhuma"}
        />
      </div>
    </div>
  );
}
