import type { StatusResponse } from "@/types/api";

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
