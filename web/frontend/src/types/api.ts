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
  filename: string;
  path?: string;
  created_at: string;
  duration_seconds: number;
  size_bytes: number;
  status: string;
}

export interface StatusResponse {
  camera_online: boolean;
  live_streaming?: boolean;
  recording?: RecordingStatus | null;
  disk_usage?: ByteUsage | null;
  memory_usage?: AvailabilityUsage | null;
  cpu_usage?: AvailabilityUsage | null;
  cleanup_estimate?: CleanupEstimate | null;
  latest_video?: Video | null;
}
