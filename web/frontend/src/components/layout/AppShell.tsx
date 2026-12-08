import { useState } from "react";
import GradientWaves from "@/components/GradientWaves";
import { CamerasSettingsView } from "@/components/cameras/CamerasSettingsView";
import { DashboardView } from "@/components/dashboard/DashboardView";
import { LiveView } from "@/components/live/LiveView";
import { RecordingsView } from "@/components/recordings/RecordingsView";
import { Navigation, type AppView } from "@/components/layout/Navigation";
import { useCameras } from "@/hooks/useCameras";

type AppShellProps = {
  onLogout: () => void;
};

const VIEW_LABELS: Record<AppView, string> = {
  dashboard: "Dashboard",
  live: "Ao vivo",
  recordings: "Gravações",
  cameras: "Câmeras",
};

export function AppShell({ onLogout }: AppShellProps) {
  const [selectedView, setSelectedView] = useState<AppView>("dashboard");
  const { cameras, reload: reloadCameras } = useCameras();

  return (
    <div className="app-shell">
      <div aria-hidden="true" className="shell-waves-layer">
        <GradientWaves
          amplitude={2.2}
          className="shell-waves"
          crestColor="#a5b4fc"
          horizonColor="#3730a3"
          intro={false}
          mouseInteraction={false}
          opacity={0.28}
          speed={0.2}
          swellOnClick={false}
          waveColor="#6366f1"
        />
      </div>

      <div className="app-shell-content">
        <header className="app-header">
          <a aria-label="Início do DVR" className="app-brand" href="#inicio">
            <span aria-hidden="true" className="brand-mark" />
            <span>DVR<span className="brand-muted"> / CÂMERAS</span></span>
          </a>
          <Navigation
            onLogout={onLogout}
            onViewChange={setSelectedView}
            selectedView={selectedView}
          />
        </header>

        <main className="app-main" id="inicio">
          <section
            aria-labelledby={`tab-${selectedView}`}
            className="app-view-panel"
            id="app-view-panel"
            role="tabpanel"
            tabIndex={0}
          >
            <div className="view-heading">
              <p className="eyebrow">VISÃO GERAL</p>
              <h1>{VIEW_LABELS[selectedView]}</h1>
            </div>
            <div hidden={selectedView !== "dashboard"}>
              <DashboardView />
            </div>
            {selectedView === "live" && <LiveView active cameras={cameras} />}
            {selectedView === "recordings" && <RecordingsView cameras={cameras} />}
            {selectedView === "cameras" && (
              <CamerasSettingsView onCamerasUpdated={reloadCameras} />
            )}
          </section>
        </main>

        <footer className="app-footer">
          <span>Monitoramento local</span>
          <span className="footer-status"><span aria-hidden="true" /> Conexão protegida</span>
        </footer>
      </div>
    </div>
  );
}
