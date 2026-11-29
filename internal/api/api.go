package api

import (
	"encoding/json"
	"errors"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"camera-server/internal/auth"
	"camera-server/internal/config"
	"camera-server/internal/database"
	"camera-server/internal/monitor"
	"camera-server/internal/recorder"
	"camera-server/internal/storage"
)

const defaultMaxMJPEGClients = 2

type Server struct {
	cfg       *config.Config
	db        *database.DB
	storage   *storage.Manager
	recorder  *recorder.Recorder
	live      *recorder.LiveHLS
	mjpeg     *recorder.LiveMJPEG
	authMgr   *auth.Manager
	frontend  string
	startedAt time.Time
}

func NewServer(cfg *config.Config, db *database.DB, st *storage.Manager, rec *recorder.Recorder, live *recorder.LiveHLS, authMgr *auth.Manager, frontendDir string) *Server {
	var rtspURL string
	if cfg != nil {
		rtspURL = cfg.Camera.RTSP
	}
	return &Server{
		cfg:       cfg,
		db:        db,
		storage:   st,
		recorder:  rec,
		live:      live,
		mjpeg:     recorder.NewLiveMJPEG(rtspURL, defaultMaxMJPEGClients),
		authMgr:   authMgr,
		frontend:  frontendDir,
		startedAt: time.Now(),
	}
}

// StopLive encerra quaisquer streams ao vivo (HLS e MJPEG) de forma determinística.
func (s *Server) StopLive() {
	if s.mjpeg != nil {
		s.mjpeg.Stop()
	}
	if s.live != nil {
		s.live.Stop()
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	// autenticação (públicas)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)

	// rotas protegidas
	protected := http.NewServeMux()
	protected.HandleFunc("GET /api/health", s.handleHealth)
	protected.HandleFunc("GET /api/status", s.handleStatus)
	protected.HandleFunc("GET /api/videos", s.handleListVideos)
	protected.HandleFunc("GET /api/videos/dates", s.handleListRecordingDates)
	protected.HandleFunc("GET /api/videos/{id}", s.handleGetVideo)
	protected.HandleFunc("DELETE /api/videos/{id}", s.handleDeleteVideo)
	protected.HandleFunc("GET /stream/{filename}", s.handleStreamVideo)
	protected.HandleFunc("GET /camera/live.m3u8", s.handleLivePlaylist)
	protected.HandleFunc("GET /camera/{segment}", s.handleLiveSegment)
	protected.HandleFunc("GET /camera/live.mjpg", s.handleLiveMJPEG)
	protected.HandleFunc("POST /api/wake", s.WakeHandler)
	mux.Handle("/api/health", s.authMgr.Middleware(protected))
	mux.Handle("/api/status", s.authMgr.Middleware(protected))
	mux.Handle("/api/videos", s.authMgr.Middleware(protected))
	mux.Handle("/api/videos/", s.authMgr.Middleware(protected))
	mux.Handle("/api/wake", s.authMgr.Middleware(protected))
	mux.Handle("/stream/", s.authMgr.Middleware(protected))
	mux.Handle("/camera/", s.authMgr.Middleware(protected))

	// frontend estático (a própria página de login também fica aqui o JS do frontend trata o redirecionamento se não autenticado)
	_ = mime.AddExtensionType(".webmanifest", "application/manifest+json")
	fileServer := http.FileServer(http.Dir(s.frontend))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sw.js":
			w.Header().Set("Cache-Control", "no-cache")
		case "/manifest.webmanifest":
			w.Header().Set("Content-Type", "application/manifest+json")
			w.Header().Set("Cache-Control", "no-cache")
		}
		fileServer.ServeHTTP(w, r)
	}))

	return withLogging(mux)
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(p []byte) (int, error) {
	r.wroteHeader = true
	return r.ResponseWriter.Write(p)
}

func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/camera/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		status := rec.status
		if !rec.wroteHeader && r.Context().Err() != nil {
			status = 499
		}
		log.Printf("[http-live] %s %s -> %d (%v)", r.Method, r.URL.Path, status, time.Since(start).Round(time.Millisecond))
	})
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// --- Auth ---

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "corpo inválido"})
		return
	}
	token, err := s.authMgr.Login(body.Username, body.Password)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	s.authMgr.SetCookieForRequest(w, r, token)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie("camera_session"); err == nil {
		s.authMgr.Logout(cookie.Value)
	}
	s.authMgr.ClearCookieForRequest(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- Status & Health ---

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	recRunning := false
	if s.recorder != nil {
		recRunning = s.recorder.GetStatus().Running
	}
	hlsRunning := s.live != nil && s.live.IsRunning()
	mjpegClients := 0
	if s.mjpeg != nil {
		mjpegClients = s.mjpeg.ClientCount()
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":             "ok",
		"recording_running":  recRunning,
		"live_hls_running":   hlsRunning,
		"live_mjpeg_clients": mjpegClients,
		"uptime_seconds":     int64(time.Since(s.startedAt).Seconds()),
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	recStatus := s.recorder.GetStatus()
	usage, _ := s.storage.DiskUsage()
	latest, _ := s.db.LatestVideo()
	cameraOnline := monitor.CameraReachable(s.cfg.Camera.RTSP)
	memUsage := monitor.GetMemoryUsage()
	cpuUsage := monitor.GetCPUUsage()
	cleanupEstimate := s.storage.EstimateCleanup()
	liveStreaming := (s.live != nil && s.live.IsRunning()) || (s.mjpeg != nil && s.mjpeg.IsRunning())
	mjpegClients := 0
	if s.mjpeg != nil {
		mjpegClients = s.mjpeg.ClientCount()
	}

	resp := map[string]interface{}{
		"camera_online":      cameraOnline,
		"recording":          recStatus,
		"disk_usage":         usage,
		"memory_usage":       memUsage,
		"cpu_usage":          cpuUsage,
		"cleanup_estimate":   cleanupEstimate,
		"latest_video":       latest,
		"live_streaming":     liveStreaming,
		"live_mjpeg_clients": mjpegClients,
		"uptime_seconds":     int64(time.Since(s.startedAt).Seconds()),
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Vídeos ---

func (s *Server) handleListVideos(w http.ResponseWriter, r *http.Request) {
	// se "date" for informado (formato YYYY-MM-DD), filtra gravações desse dia
	if date := r.URL.Query().Get("date"); date != "" {
		if len(date) != 10 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "formato de data inválido (use YYYY-MM-DD)"})
			return
		}
		if _, err := time.Parse("2006-01-02", date); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "formato de data inválido (use YYYY-MM-DD)"})
			return
		}
		videos, err := s.db.ListVideosByDate(date)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, videos)
		return
	}

	const maxVideosLimit = 200
	limit := 50
	offset := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > maxVideosLimit {
		limit = maxVideosLimit
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	videos, err := s.db.ListVideos(limit, offset)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, videos)
}

// handleListRecordingDates retorna as datas (YYYY-MM-DD) que possuem gravação, usado para marcar no calendário do frontend quais dias têm vídeo disponível.
func (s *Server) handleListRecordingDates(w http.ResponseWriter, r *http.Request) {
	dates, err := s.db.RecordingDates()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, dates)
}

func (s *Server) handleGetVideo(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id inválido"})
		return
	}
	video, err := s.db.GetVideo(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "vídeo não encontrado"})
		return
	}
	writeJSON(w, http.StatusOK, video)
}

func (s *Server) handleDeleteVideo(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id inválido"})
		return
	}
	if err := s.storage.DeleteVideo(id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "excluído"})
}

func (s *Server) handleStreamVideo(w http.ResponseWriter, r *http.Request) {
	filename := r.PathValue("filename")
	// evita path traversal
	if strings.Contains(filename, "..") || strings.ContainsAny(filename, "/\\") {
		http.Error(w, "nome de arquivo inválido", http.StatusBadRequest)
		return
	}
	video, err := s.db.GetVideoByFilename(filename)
	if err != nil {
		http.Error(w, "vídeo não encontrado", http.StatusNotFound)
		return
	}
	if _, err := os.Stat(video.Path); err != nil {
		http.Error(w, "arquivo não encontrado no disco", http.StatusNotFound)
		return
	}
	http.ServeFile(w, r, video.Path)
}

// --- Live view (HLS) ---

func hlsPlaylistReady(hlsDir, playlistPath string) bool {
	data, err := os.ReadFile(playlistPath)
	if err != nil || len(data) == 0 {
		return false
	}
	content := string(data)
	if !strings.Contains(content, "#EXTM3U") {
		return false
	}

	hasSegment := false
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXT-X-MAP:URI=") {
			uri := strings.TrimPrefix(line, "#EXT-X-MAP:URI=")
			uri = strings.Trim(uri, "\"")
			if uri != "" {
				info, err := os.Stat(filepath.Join(hlsDir, filepath.Base(uri)))
				if err != nil || info.Size() == 0 {
					return false
				}
			}
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasSuffix(line, ".m4s") || strings.HasSuffix(line, ".ts") || strings.HasSuffix(line, ".mp4") {
			info, err := os.Stat(filepath.Join(hlsDir, filepath.Base(line)))
			if err == nil && info.Size() > 0 {
				hasSegment = true
			}
		}
	}
	return hasSegment
}

func (s *Server) handleLivePlaylist(w http.ResponseWriter, r *http.Request) {
	// Libera o hub MJPEG ativo antes de abrir o FFmpeg HLS para não exceder
	// o limite de sessões RTSP simultâneas da câmera (recorder + 1 live).
	if !s.live.IsRunning() && s.mjpeg != nil {
		s.mjpeg.Stop()
	}
	if err := s.live.Touch(); err != nil {
		http.Error(w, "erro ao iniciar stream ao vivo: "+err.Error(), http.StatusInternalServerError)
		return
	}
	hlsDir := filepath.Join(s.cfg.Storage.Path, "hls")
	path := filepath.Join(hlsDir, "live.m3u8")

	// o ffmpeg leva alguns segundos para gerar init.mp4, os primeiros segmentos e uma playlist válida;
	// espera até ~8s respeitando cancelamento do cliente.
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for !hlsPlaylistReady(hlsDir, path) {
		if !s.live.IsRunning() {
			http.Error(w, "falha ao iniciar stream ao vivo", http.StatusServiceUnavailable)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-deadline.C:
			http.Error(w, "stream ainda iniciando, tente novamente em instantes", http.StatusServiceUnavailable)
			return
		case <-ticker.C:
		}
	}

	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	http.ServeFile(w, r, path)
}

func (s *Server) handleLiveSegment(w http.ResponseWriter, r *http.Request) {
	segment := r.PathValue("segment")
	isValidExt := strings.HasSuffix(segment, ".m4s") || strings.HasSuffix(segment, ".mp4")
	if segment == "" || !isValidExt || strings.Contains(segment, "..") || strings.ContainsAny(segment, "/\\%") || filepath.Base(segment) != segment {
		http.Error(w, "segmento inválido", http.StatusBadRequest)
		return
	}
	s.live.Touch()
	path := filepath.Join(s.cfg.Storage.Path, "hls", segment)
	if _, err := os.Stat(path); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	http.ServeFile(w, r, path)
}

/*
	handleLiveMJPEG serve a visualização ao vivo via MJPEG (multipart HTTP),

alternativa mais simples e universalmente compatível ao HLS: sem MediaSource,
sem container de vídeo — só uma sequência de JPEGs que qualquer navegador exibe
direto numa tag <img>. Sem áudio.
Um único processo ffmpeg é compartilhado entre os clientes MJPEG conectados
(respeitando o limite configurado) e encerrado quando o último cliente sai.
*/
func (s *Server) handleLiveMJPEG(w http.ResponseWriter, r *http.Request) {
	// Encerra o FFmpeg HLS antes de iniciar MJPEG para liberar a vaga RTSP na câmera.
	if s.live != nil {
		s.live.Stop()
	}

	frames, unsubscribe, err := s.mjpeg.Subscribe()
	if err != nil {
		if errors.Is(err, recorder.ErrMJPEGClientLimitReached) {
			http.Error(w, "limite de transmissões ao vivo atingido, tente novamente em instantes", http.StatusServiceUnavailable)
			return
		}
		log.Printf("[live-mjpeg] erro ao iniciar stream compartilhado: %v", err)
		http.Error(w, "erro ao iniciar stream MJPEG", http.StatusInternalServerError)
		return
	}
	defer unsubscribe()

	log.Printf("[live-mjpeg] cliente conectado (%s, ativos=%d)", r.RemoteAddr, s.mjpeg.ClientCount())

	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=ffmpeg")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	for {
		select {
		case <-r.Context().Done():
			log.Printf("[live-mjpeg] cliente desconectado (%s)", r.RemoteAddr)
			return
		case frame, ok := <-frames:
			if !ok {
				log.Printf("[live-mjpeg] stream encerrado (%s)", r.RemoteAddr)
				return
			}
			if _, writeErr := w.Write(frame); writeErr != nil {
				log.Printf("[live-mjpeg] erro de escrita para %s, encerrando", r.RemoteAddr)
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
	}
}
