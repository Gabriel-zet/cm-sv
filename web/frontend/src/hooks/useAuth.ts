import { useCallback, useEffect, useRef, useState } from "react";
import {
  getStatus,
  login as loginRequest,
  logout as logoutRequest,
  subscribeToUnauthorized,
} from "@/lib/api";

export type AuthState = "checking" | "authenticated" | "anonymous";

export function useAuth() {
  const [state, setState] = useState<AuthState>("checking");
  const mounted = useRef(false);
  const generation = useRef(0);

  useEffect(() => {
    mounted.current = true;
    const unsubscribe = subscribeToUnauthorized(() => {
      generation.current += 1;
      setState("anonymous");
    });
    const statusGeneration = ++generation.current;

    void getStatus()
      .then(() => {
        if (mounted.current && generation.current === statusGeneration) {
          setState("authenticated");
        }
      })
      .catch(() => {
        if (mounted.current && generation.current === statusGeneration) {
          setState("anonymous");
        }
      });

    return () => {
      mounted.current = false;
      generation.current += 1;
      unsubscribe();
    };
  }, []);

  const login = useCallback(async (username: string, password: string) => {
    const loginGeneration = ++generation.current;
    await loginRequest(username, password);
    if (mounted.current && generation.current === loginGeneration) {
      setState("authenticated");
    }
  }, []);

  const logout = useCallback(async () => {
    generation.current += 1;
    // Unmount the authenticated shell immediately so its selected view is cleared.
    if (mounted.current) setState("anonymous");
    try {
      await logoutRequest();
    } catch {
      // The local session is cleared even when the server cannot be reached.
    }
  }, []);

  return { state, login, logout };
}
