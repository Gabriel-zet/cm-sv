import type {
  CameraSettings,
  CameraSettingsUpdate,
  CameraSummary,
  StatusResponse,
  StorageSettings,
  Video,
} from "@/types/api";

type UnauthorizedListener = () => void;
const unauthorizedListeners = new Set<UnauthorizedListener>();

export function subscribeToUnauthorized(listener: UnauthorizedListener): () => void {
  unauthorizedListeners.add(listener);
  return () => unauthorizedListeners.delete(listener);
}

export class ApiError extends Error {
  readonly status: number;

  constructor(message: string, status: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

export async function apiFetch(
  path: string,
  init: RequestInit = {},
): Promise<Response> {
  const headers = new Headers(init.headers);
  if (!headers.has("Accept")) headers.set("Accept", "application/json");
  if (init.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  const response = await fetch(path, {
    ...init,
    method: init.method ?? "GET",
    headers,
    credentials: init.credentials ?? "include",
  });

  if (response.status === 401) {
    unauthorizedListeners.forEach((listener) => listener());
  }
  return response;
}

async function responseError(response: Response, fallback: string): Promise<ApiError> {
  let message = fallback;
  try {
    const body: unknown = await response.json();
    if (
      typeof body === "object" &&
      body !== null &&
      "error" in body &&
      typeof body.error === "string" &&
      body.error.trim()
    ) {
      message = body.error;
    }
  } catch {
    // Use the Portuguese fallback when the server does not return JSON.
  }
  return new ApiError(message, response.status);
}

export async function login(username: string, password: string): Promise<void> {
  let response: Response;
  try {
    response = await apiFetch("/api/login", {
      method: "POST",
      body: JSON.stringify({ username, password }),
    });
  } catch (error) {
    throw new Error("Erro de conexão com o servidor", { cause: error });
  }

  if (!response.ok) throw await responseError(response, "Falha no login");
}

export async function logout(): Promise<void> {
  const response = await apiFetch("/api/logout", { method: "POST" });
  if (!response.ok) throw await responseError(response, "Falha ao sair");
}

export async function getStatus(): Promise<StatusResponse> {
  const response = await apiFetch("/api/status");
  if (!response.ok) throw await responseError(response, "Não foi possível verificar a sessão");
  return (await response.json()) as StatusResponse;
}

export async function getCameras(): Promise<CameraSummary[]> {
  const response = await apiFetch("/api/cameras");
  if (!response.ok) throw await responseError(response, "Não foi possível carregar as câmeras");
  const payload: unknown = await response.json();
  return Array.isArray(payload) ? (payload as CameraSummary[]) : [];
}

export async function updateCameraSettings(
  cameraId: string,
  settings: CameraSettingsUpdate,
): Promise<CameraSettings> {
  const response = await apiFetch(`/api/cameras/${encodeURIComponent(cameraId)}/settings`, {
    method: "PUT",
    body: JSON.stringify(settings),
  });
  if (!response.ok) throw await responseError(response, "Não foi possível salvar as configurações da câmera");
  return (await response.json()) as CameraSettings;
}

export async function getStorageSettings(): Promise<StorageSettings> {
  const response = await apiFetch("/api/storage/settings");
  if (!response.ok) throw await responseError(response, "Não foi possível carregar os limites de armazenamento");
  return (await response.json()) as StorageSettings;
}

export async function updateStorageSettings(settings: StorageSettings): Promise<StorageSettings> {
  const response = await apiFetch("/api/storage/settings", {
    method: "PUT",
    body: JSON.stringify(settings),
  });
  if (!response.ok) throw await responseError(response, "Não foi possível salvar os limites de armazenamento");
  return (await response.json()) as StorageSettings;
}

export async function getRecordings(date: string, cameraId?: string): Promise<Video[]> {
  const query = cameraId
    ? `date=${encodeURIComponent(date)}&camera_id=${encodeURIComponent(cameraId)}`
    : `date=${date}`;
  const response = await apiFetch(`/api/videos?${query}`);
  if (!response.ok) throw await responseError(response, "Não foi possível carregar as gravações");
  const payload: unknown = await response.json();
  return Array.isArray(payload) ? (payload as Video[]) : [];
}

export async function deleteVideo(id: number): Promise<void> {
  const response = await apiFetch(`/api/videos/${id}`, { method: "DELETE" });
  if (!response.ok) throw await responseError(response, "Não foi possível excluir a gravação");
}

export async function wakeComputer(): Promise<void> {
  const response = await apiFetch("/api/wake", { method: "POST" });
  if (!response.ok) throw await responseError(response, "Falha ao acordar o computador");
}

export function getLiveMjpegUrl(timestamp = Date.now(), cameraId?: string): string {
  if (cameraId) {
    return `/cameras/${encodeURIComponent(cameraId)}/live.mjpg?t=${timestamp}`;
  }
  return `/camera/live.mjpg?t=${timestamp}`;
}

export function getLiveHlsUrl(cameraId?: string): string {
  if (cameraId) {
    return `/cameras/${encodeURIComponent(cameraId)}/live.m3u8`;
  }
  return "/camera/live.m3u8";
}

export function streamUrl(filename: string): string {
  return `/stream/${encodeURIComponent(filename)}`;
}
