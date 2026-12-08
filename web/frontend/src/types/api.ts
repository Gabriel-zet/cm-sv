export interface RecordingStatus {
  running: boolean;
  started_at?: string;
  restart_count?: number;
  last_error?: string;
}

export interface ByteUsage {
  total_bytes?: number;
  used_bytes?: number;
  free_bytes?: number;
  used_pct?: number;
}

export interface AvailabilityUsage {
  available: boolean;
  used_pct?: number;
  total_bytes?: number;
  used_bytes?: number;
}

export interface CleanupEstimate {
  available: boolean;
  seconds_until?: number;
  message?: string;
}

export interface Video {
  id: number;
  camera_id?: string;
  filename: string;
  path?: string;
  created_at: string;
  duration_seconds: number;
  size_bytes: number;
  status: string;
}

export interface StatusResponse {
  camera_online: boolean;
  default_camera_id?: string;
  cameras_count?: number;
  live_streaming?: boolean;
  recording?: RecordingStatus | null;
  disk_usage?: ByteUsage | null;
  memory_usage?: AvailabilityUsage | null;
  cpu_usage?: AvailabilityUsage | null;
  cleanup_estimate?: CleanupEstimate | null;
  latest_video?: Video | null;
}

export type CameraMode = "rtsp_pull" | "push_ingest";

export interface HeartbeatTelemetry {
  queue_depth?: number;
  battery_pct?: number;
  source_info?: string;
}

export interface CameraSummary {
  id: string;
  name: string;
  mode: CameraMode;
  enabled: boolean;
  online: boolean;
  quota_pct: number;
  segment_minutes: number;
  offline_after_seconds: number;
  used_bytes: number;
  last_seen?: string;
  telemetry?: HeartbeatTelemetry | null;
  live_streaming: boolean;
  live_mjpeg_clients: number;
  recording: RecordingStatus;
  latest_video?: Video | null;
}

export interface CameraSettings {
  camera_id: string;
  name: string;
  enabled: boolean;
  quota_pct: number;
  segment_minutes: number;
  offline_after_seconds: number;
  updated_at?: string;
}

export interface CameraSettingsUpdate {
  name: string;
  enabled: boolean;
  quota_pct: number;
  segment_minutes: number;
  offline_after_seconds: number;
}

export interface StorageSettings {
  max_usage: number;
  target_low: number;
  updated_at?: string;
}
