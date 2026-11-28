import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "./index.css";

function App() {
  return (
    <main className="mx-auto flex min-h-screen max-w-3xl flex-col justify-center gap-3 px-6 py-12">
      <h1 className="text-3xl font-semibold tracking-tight">Frontend scaffold</h1>
      <p className="text-muted-foreground">
        React, Vite, Tailwind CSS, and shadcn Base UI are ready.
      </p>
    </main>
  );
}

const rootElement = document.getElementById("root");

if (!rootElement) {
  throw new Error('Missing React root element with id="root".');
}

createRoot(rootElement).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
