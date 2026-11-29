import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { AppShell } from "@/components/layout/AppShell";
import { LoginView } from "@/components/auth/LoginView";
import { useAuth } from "@/hooks/useAuth";
import { registerServiceWorker } from "@/lib/pwa";
import "./index.css";

function App() {
  const auth = useAuth();

  if (auth.state === "checking") {
    return (
      <main aria-live="polite" className="auth-checking" role="status">
        Verificando sessão…
      </main>
    );
  }

  if (auth.state === "anonymous") {
    return <LoginView onLogin={auth.login} />;
  }

  return <AppShell onLogout={auth.logout} />;
}

document.documentElement.classList.add("dark");

const rootElement = document.getElementById("root");

if (!rootElement) {
  throw new Error('Missing React root element with id="root".');
}

createRoot(rootElement).render(
  <StrictMode>
    <App />
  </StrictMode>,
);

if (import.meta.env.PROD) {
  void registerServiceWorker();
}
