import { useCallback, useEffect, useState } from "react";
import { getStatus, login as loginRequest, logout as logoutRequest } from "@/lib/api";

export type AuthState = "checking" | "authenticated" | "anonymous";

export function useAuth() {
  const [state, setState] = useState<AuthState>("checking");

  useEffect(() => {
    let mounted = true;

    void getStatus()
      .then(() => {
        if (mounted) setState("authenticated");
      })
      .catch(() => {
        if (mounted) setState("anonymous");
      });

    return () => {
      mounted = false;
    };
  }, []);

  const login = useCallback(async (username: string, password: string) => {
    await loginRequest(username, password);
    setState("authenticated");
  }, []);

  const logout = useCallback(async () => {
    // Unmount the authenticated shell immediately so its selected view is cleared.
    setState("anonymous");
    try {
      await logoutRequest();
    } catch {
      // The local session is cleared even when the server cannot be reached.
    }
  }, []);

  return { state, login, logout };
}
