(function () {
  const loginView = document.getElementById("login-view");
  const appView = document.getElementById("app-view");

  // --- Login ---
  async function checkAuth() {
    const res = await fetch("/api/status");
    if (res.ok) {
      showApp();
    } else {
      showLogin();
    }
  }

  function showLogin() {
    loginView.style.display = "block";
    appView.style.display = "none";
  }

  function showApp() {
    loginView.style.display = "none";
    appView.style.display = "block";
    startDashboardPolling();
    loadRecordings();
  }

  document.getElementById("login-btn").addEventListener("click", async () => {
    const username = document.getElementById("login-user").value;
    const password = document.getElementById("login-pass").value;
    const errEl = document.getElementById("login-error");
    errEl.textContent = "";

    try {
      const res = await fetch("/api/login", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ username, password }),
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        errEl.textContent = data.error || "Falha no login";
        return;
      }
      showApp();
    } catch (e) {
      errEl.textContent = "Erro de conexão com o servidor";
    }
  });

  document.getElementById("logout-btn").addEventListener("click", async () => {
    await fetch("/api/logout", { method: "POST" });
    stopDashboardPolling();
    showLogin();
  });

  // --- Tabs ---
  document.querySelectorAll(".tab-btn").forEach((btn) => {
    btn.addEventListener("click", () => {
      document.querySelectorAll(".tab-btn").forEach((b) => b.classList.remove("active"));
      document.querySelectorAll(".tab").forEach((t) => t.classList.remove("active"));
      btn.classList.add("active");
      document.getElementById("tab-" + btn.dataset.tab).classList.add("active");

      if (btn.dataset.tab === "live") {
        startLive();
      } else {
        stopLive();
      }
      if (btn.dataset.tab === "recordings") {
        loadRecordings();
      }
    });
  });

  // --- Dashboard ---
  let dashboardInterval = null;

  function formatBytes(bytes) {
    if (!bytes) return "0 B";
    const units = ["B", "KB", "MB", "GB", "TB"];
    let i = 0;
    let n = bytes;
    while (n >= 1024 && i < units.length - 1) {
      n /= 1024;
      i++;
    }
    return n.toFixed(1) + " " + units[i];
  }

  function formatDuration(seconds) {
    if (!seconds) return "0min";
    const m = Math.floor(seconds / 60);
    const s = seconds % 60;
    return m > 0 ? `${m}min ${s}s` : `${s}s`;
  }

  function formatETA(seconds) {
    if (seconds < 60) return "menos de 1min";
    const days = Math.floor(seconds / 86400);
    const hours = Math.floor((seconds % 86400) / 3600);
    const minutes = Math.floor((seconds % 3600) / 60);
    if (days > 0) return `~${days}d ${hours}h`;
    if (hours > 0) return `~${hours}h ${minutes}min`;
    return `~${minutes}min`;
  }

  async function refreshDashboard() {
    try {
      const res = await fetch("/api/status");
      if (!res.ok) {
        if (res.status === 401) { stopDashboardPolling(); showLogin(); }
        return;
      }
      const data = await res.json();

      const camEl = document.getElementById("cam-status");
      camEl.textContent = data.camera_online ? "🟢 Online" : "🔴 Offline";

      const recEl = document.getElementById("rec-status");
      recEl.textContent = data.recording && data.recording.running ? "🔴 Gravando" : "⏸ Parado";

      const diskEl = document.getElementById("disk-status");
      const progEl = document.getElementById("disk-progress");
      if (data.disk_usage) {
        const pct = data.disk_usage.used_pct.toFixed(1);
        diskEl.textContent = `${pct}% (${formatBytes(data.disk_usage.used_bytes)} / ${formatBytes(data.disk_usage.total_bytes)})`;
        progEl.style.width = pct + "%";
        progEl.style.background = data.disk_usage.used_pct > 85 ? "var(--red)" : "var(--accent)";
      }

      const ramEl = document.getElementById("ram-status");
      const ramProgEl = document.getElementById("ram-progress");
      if (data.memory_usage && data.memory_usage.available) {
        const pct = data.memory_usage.used_pct.toFixed(1);
        ramEl.textContent = `${pct}% (${formatBytes(data.memory_usage.used_bytes)} / ${formatBytes(data.memory_usage.total_bytes)})`;
        ramProgEl.style.width = pct + "%";
        ramProgEl.style.background = data.memory_usage.used_pct > 85 ? "var(--red)" : "var(--accent)";
      } else {
        ramEl.textContent = "Indisponível";
      }

      const cpuEl = document.getElementById("cpu-status");
      if (data.cpu_usage && data.cpu_usage.available) {
        cpuEl.textContent = `${data.cpu_usage.used_pct.toFixed(1)}%`;
      } else {
        cpuEl.textContent = "Calculando...";
      }

      const cleanupEl = document.getElementById("cleanup-status");
      if (data.cleanup_estimate) {
        const est = data.cleanup_estimate;
        if (!est.available) {
          cleanupEl.textContent = est.message || "Indisponível";
        } else if (!est.seconds_until || est.seconds_until <= 0) {
          cleanupEl.textContent = "Em breve";
        } else {
          cleanupEl.textContent = formatETA(est.seconds_until);
        }
      }

      const lastEl = document.getElementById("last-video");
      lastEl.textContent = data.latest_video ? data.latest_video.filename : "Nenhuma";
    } catch (e) {
      // silencioso: próxima tentativa em breve
    }
  }

  function startDashboardPolling() {
    refreshDashboard();
    dashboardInterval = setInterval(refreshDashboard, 5000);
  }

  function stopDashboardPolling() {
    if (dashboardInterval) clearInterval(dashboardInterval);
  }

  // --- Recordings (filtro por data) ---
  function toDateStr(d) {
    const pad = (n) => String(n).padStart(2, "0");
    return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
  }

  let selectedDate = toDateStr(new Date());

  function setSelectedDate(dateStr) {
    selectedDate = dateStr;
    document.getElementById("date-picker").value = dateStr;
    loadRecordings();
  }

  document.getElementById("date-picker").addEventListener("change", (e) => {
    if (e.target.value) setSelectedDate(e.target.value);
  });

  document.getElementById("date-prev").addEventListener("click", () => {
    const d = new Date(selectedDate + "T00:00:00");
    d.setDate(d.getDate() - 1);
    setSelectedDate(toDateStr(d));
  });

  document.getElementById("date-next").addEventListener("click", () => {
    const d = new Date(selectedDate + "T00:00:00");
    d.setDate(d.getDate() + 1);
    setSelectedDate(toDateStr(d));
  });

  document.getElementById("date-today").addEventListener("click", () => {
    setSelectedDate(toDateStr(new Date()));
  });

  async function loadRecordings() {
    document.getElementById("date-picker").value = selectedDate;

    const listEl = document.getElementById("recordings-list");
    listEl.innerHTML = "<p style='color:var(--text-dim)'>Carregando...</p>";
    try {
      const res = await fetch(`/api/videos?date=${selectedDate}`);
      if (!res.ok) return;
      const videos = await res.json();

      if (!videos || videos.length === 0) {
        listEl.innerHTML = "<p style='color:var(--text-dim)'>Nenhuma gravação nesse dia.</p>";
        return;
      }

      listEl.innerHTML = "";
      videos.forEach((v) => {
        const item = document.createElement("div");
        item.className = "recording-item";
        const time = new Date(v.created_at).toLocaleTimeString("pt-BR");
        item.innerHTML = `
          <div class="recording-info">
            <span class="recording-name">${v.filename}</span>
            <span class="recording-meta">${time} · ${formatBytes(v.size_bytes)} · ${formatDuration(v.duration_seconds)}</span>
          </div>
          <div class="recording-actions">
            <button class="play">▶ Assistir</button>
            <a href="/stream/${encodeURIComponent(v.filename)}" download>
              <button type="button">⬇ Baixar</button>
            </a>
            <button class="delete">🗑 Excluir</button>
          </div>
        `;
        item.querySelector(".play").addEventListener("click", () => playVideo(v.filename));
        item.querySelector(".delete").addEventListener("click", () => deleteVideo(v.id));
        listEl.appendChild(item);
      });
    } catch (e) {
      listEl.innerHTML = "<p style='color:var(--red)'>Erro ao carregar gravações.</p>";
    }
  }

  function playVideo(filename) {
    const modal = document.getElementById("player-modal");
    const player = document.getElementById("modal-player");
    player.src = `/stream/${encodeURIComponent(filename)}`;
    modal.classList.add("open");
    player.play();
  }

  document.getElementById("close-player").addEventListener("click", () => {
    const modal = document.getElementById("player-modal");
    const player = document.getElementById("modal-player");
    player.pause();
    player.src = "";
    modal.classList.remove("open");
  });

  async function deleteVideo(id) {
    if (!confirm("Excluir esta gravação permanentemente?")) return;
    const res = await fetch(`/api/videos/${id}`, { method: "DELETE" });
    if (res.ok) {
      loadRecordings();
    } else {
      alert("Erro ao excluir vídeo.");
    }
  }

  // --- Live view (MJPEG) ---
  function startLive() {
    const img = document.getElementById("live-player");
    // cache-buster no final evita o navegador reusar uma conexão MJPEG antiga
    img.src = "/camera/live.mjpg?t=" + Date.now();
  }

  function stopLive() {
    const img = document.getElementById("live-player");
    img.src = ""; // encerra a conexão HTTP, o que mata o ffmpeg no servidor
  }

// --- Wake-on-LAN ---
async function wakePC() {
  try {
    const res = await fetch("/api/wake", {
      method: "POST"
    });

    if (res.ok) {
      alert("PC acordado!");
    } else {
      const data = await res.json().catch(() => ({}));
      alert(data.error || "Falha ao acordar o PC.");
    }
  } catch (e) {
    alert("Erro de conexão com o servidor.");
  }
}
  // --- Init ---
  checkAuth();
})();
