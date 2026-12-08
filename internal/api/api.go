package api

import (
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"camera-server/internal/auth"
	"camera-server/internal/camera"
	"camera-server/internal/config"
	"camera-server/internal/database"
	"camera-server/internal/monitor"
	"camera-server/internal/recorder"
	"camera-server/internal/storage"
)

const (
	defaultMaxMJPEGClients = 2
	maxJSONBodyBytes       = 8 * 1024
)

type Server struct {
	cfg               *config.Config
	db                *database.DB
	storage           *storage.Manager
	recorder          *recorder.Recorder
	live              *recorder.LiveHLS
	mjpeg             *recorder.LiveMJPEG
	camMgr            *camera.Manager
	authMgr           *auth.Manager
	frontend          string
	startedAt         time.Time
	loginLimiter      *ipRateLimiter
	ingestFailLimiter *ipRateLimiter
}

func NewServer(cfg *config.Config, db *database.DB, st *storage.Manager, rec *recorder.Recorder, live *recorder.LiveHLS, authMgr *auth.Manager, frontendDir string) *Server {
	var rtspURL string
	if cfg != nil {
		rtspURL = cfg.Camera.RTSP
	}
	return &Server{
		cfg:               cfg,
		db:                db,
		storage:           st,
		recorder:          rec,
		live:              live,
		mjpeg:             recorder.NewLiveMJPEG(rtspURL, defaultMaxMJPEGClients),
		authMgr:           authMgr,
		frontend:          frontendDir,
		startedAt:         time.Now(),
		loginLimiter:      newIPRateLimiter(10, time.Minute, 2048),
		ingestFailLimiter: newIPRateLimiter(20, time.Minute, 2048),
	}
}

func NewServerWithManager(cfg *config.Config, db *database.DB, st *storage.Manager, camMgr *camera.Manager, authMgr *auth.Manager, frontendDir string) *Server {
	srv := &Server{
		cfg:               cfg,
		db:                db,
		storage:           st,
		camMgr:            camMgr,
		authMgr:           authMgr,
		frontend:          frontendDir,
		startedAt:         time.Now(),
		loginLimiter:      newIPRateLimiter(10, time.Minute, 2048),
		ingestFailLimiter: newIPRateLimiter(20, time.Minute, 2048),
	}
	if camMgr != nil {
		if def := camMgr.Default(); def != nil {
			srv.recorder = def.Recorder
			srv.live = def.LiveHLS
			srv.mjpeg = def.LiveMJPEG
		}
	}
	return srv
}

// StopLive encerra quaisquer streams ao vivo (HLS e MJPEG) de forma determinística.
func (s *Server) StopLive() {
	if s.camMgr != nil {
		s.camMgr.StopAllLive()
		return
	}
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

	// ingestão de câmeras externas push_ingest (autenticação por token dedicado)
	mux.HandleFunc("POST /api/ingest/{id}/heartbeat", s.handleIngestHeartbeat)
	mux.HandleFunc("POST /api/ingest/{id}/segment", s.handleIngestSegment)
	mux.HandleFunc("POST /api/ingest/{id}/live", s.handleIngestLive)

	// rotas protegidas
	protected := http.NewServeMux()
	protected.HandleFunc("GET /api/health", s.handleHealth)
	protected.HandleFunc("GET /api/status", s.handleStatus)
	protected.HandleFunc("GET /api/cameras", s.handleListCameras)
	protected.HandleFunc("GET /api/cameras/{id}/status", s.handleCameraStatus)
	protected.HandleFunc("GET /api/cameras/{id}/settings", s.handleGetCameraSettings)
	protected.HandleFunc("PUT /api/cameras/{id}/settings", s.handleUpdateCameraSettings)
	protected.HandleFunc("GET /api/storage/settings", s.handleGetStorageSettings)
	protected.HandleFunc("PUT /api/storage/settings", s.handleUpdateStorageSettings)
	protected.HandleFunc("GET /api/videos", s.handleListVideos)
	protected.HandleFunc("GET /api/videos/dates", s.handleListRecordingDates)
	protected.HandleFunc("GET /api/videos/{id}", s.handleGetVideo)
	protected.HandleFunc("DELETE /api/videos/{id}", s.handleDeleteVideo)
	protected.HandleFunc("GET /stream/{filename}", s.handleStreamVideo)
	protected.HandleFunc("GET /camera/live.m3u8", s.handleLivePlaylist)
	protected.HandleFunc("GET /camera/{segment}", s.handleLiveSegment)
	protected.HandleFunc("GET /camera/live.mjpg", s.handleLiveMJPEG)
	protected.HandleFunc("GET /cameras/{id}/live.m3u8", s.handleCameraLivePlaylist)
	protected.HandleFunc("GET /cameras/{id}/live.mjpg", s.handleCameraLiveMJPEG)
	protected.HandleFunc("GET /cameras/{id}/{segment}", s.handleCameraLiveSegment)
	protected.HandleFunc("POST /api/wake", s.WakeHandler)
	mux.Handle("/api/health", s.authMgr.Middleware(protected))
	mux.Handle("/api/status", s.authMgr.Middleware(protected))
	mux.Handle("/api/cameras", s.authMgr.Middleware(protected))
	mux.Handle("/api/cameras/", s.authMgr.Middleware(protected))
	mux.Handle("/api/storage/", s.authMgr.Middleware(protected))
	mux.Handle("/api/videos", s.authMgr.Middleware(protected))
	mux.Handle("/api/videos/", s.authMgr.Middleware(protected))
	mux.Handle("/api/wake", s.authMgr.Middleware(protected))
	mux.Handle("/stream/", s.authMgr.Middleware(protected))
	mux.Handle("/camera/", s.authMgr.Middleware(protected))
	mux.Handle("/cameras/", s.authMgr.Middleware(protected))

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

	return withSecurityHeaders(withLogging(mux))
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

func withSecurityHeaders(next http.Handler) http.Handler {
	const csp = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; media-src 'self' blob:; worker-src 'self' blob:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Content-Security-Policy", csp)
		next.ServeHTTP(w, r)
	})
}

func withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/camera/") && !strings.HasPrefix(r.URL.Path, "/cameras/") {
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

func decodeLimitedJSON(r *http.Request, dst interface{}, maxBytes int64) (int, string) {
	if r.Body == nil {
		return http.StatusBadRequest, "corpo inválido"
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		return http.StatusBadRequest, "corpo inválido"
	}
	if int64(len(data)) > maxBytes {
		return http.StatusRequestEntityTooLarge, "corpo excede o tamanho máximo permitido"
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return http.StatusBadRequest, "corpo inválido"
	}
	return 0, ""
}

// --- Auth ---

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	ip := clientIP(r)
	if blocked, retryAfter := s.loginLimiter.IsBlocked(ip); blocked {
		secs := int(retryAfter.Seconds()) + 1
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "muitas tentativas de login, aguarde e tente novamente"})
		return
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if status, msg := decodeLimitedJSON(r, &body, maxJSONBodyBytes); status != 0 {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	token, err := s.authMgr.Login(body.Username, body.Password)
	if err != nil {
		s.loginLimiter.RecordFailure(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": err.Error()})
		return
	}
	s.loginLimiter.Reset(ip)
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

func (s *Server) resolveDefaultLive() (*recorder.LiveHLS, *recorder.LiveMJPEG) {
	if s.camMgr != nil {
		if def := s.camMgr.Default(); def != nil {
			return def.LiveHLS, def.LiveMJPEG
		}
	}
	return s.live, s.mjpeg
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	recRunning := false
	hlsRunning := false
	mjpegClients := 0
	camerasTotal := 1
	camerasEnabled := 1

	if s.camMgr != nil {
		list := s.camMgr.List()
		camerasTotal = len(list)
		camerasEnabled = 0
		for _, rt := range list {
			if rt.GetSettings().Enabled {
				camerasEnabled++
			}
			if rt.Recorder != nil && rt.Recorder.GetStatus().Running {
				recRunning = true
			}
			if rt.LiveHLS != nil && rt.LiveHLS.IsRunning() {
				hlsRunning = true
			}
			if rt.LiveMJPEG != nil {
				mjpegClients += rt.LiveMJPEG.ClientCount()
			}
			if rt.PushLive != nil {
				mjpegClients += rt.PushLive.ClientCount()
			}
		}
	} else {
		if s.recorder != nil {
			recRunning = s.recorder.GetStatus().Running
		}
		hlsRunning = s.live != nil && s.live.IsRunning()
		if s.mjpeg != nil {
			mjpegClients = s.mjpeg.ClientCount()
		}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":             "ok",
		"recording_running":  recRunning,
		"live_hls_running":   hlsRunning,
		"live_mjpeg_clients": mjpegClients,
		"cameras_total":      camerasTotal,
		"cameras_enabled":    camerasEnabled,
		"uptime_seconds":     int64(time.Since(s.startedAt).Seconds()),
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	var recStatus recorder.Status
	var latest *database.Video
	cameraOnline := false
	liveStreaming := false
	mjpegClients := 0
	defaultCamID := config.DefaultCameraID
	camerasCount := 1

	if s.camMgr != nil {
		list := s.camMgr.List()
		camerasCount = len(list)
		if def := s.camMgr.Default(); def != nil {
			defaultCamID = def.Config.ID
			cameraOnline = s.camMgr.IsOnline(def)
			if def.Recorder != nil {
				recStatus = def.Recorder.GetStatus()
			}
			liveStreaming = (def.LiveHLS != nil && def.LiveHLS.IsRunning()) || (def.LiveMJPEG != nil && def.LiveMJPEG.IsRunning())
			if def.LiveMJPEG != nil {
				mjpegClients = def.LiveMJPEG.ClientCount()
			}
			if s.db != nil {
				latest, _ = s.db.LatestVideoByCamera(def.Config.ID)
			}
		}
	} else {
		if s.recorder != nil {
			recStatus = s.recorder.GetStatus()
		}
		if s.db != nil {
			latest, _ = s.db.LatestVideo()
		}
		if s.cfg != nil {
			cameraOnline = monitor.CameraReachable(s.cfg.Camera.RTSP)
		}
		liveStreaming = (s.live != nil && s.live.IsRunning()) || (s.mjpeg != nil && s.mjpeg.IsRunning())
		if s.mjpeg != nil {
			mjpegClients = s.mjpeg.ClientCount()
		}
	}

	var usage storage.DiskUsage
	var cleanupEstimate storage.CleanupEstimate
	if s.storage != nil {
		usage, _ = s.storage.DiskUsage()
		cleanupEstimate = s.storage.EstimateCleanup()
	}
	memUsage := monitor.GetMemoryUsage()
	cpuUsage := monitor.GetCPUUsage()

	resp := map[string]interface{}{
		"camera_online":      cameraOnline,
		"default_camera_id":  defaultCamID,
		"cameras_count":      camerasCount,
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

// --- Multi-câmera e Configurações (SQLite) ---

func (s *Server) handleListCameras(w http.ResponseWriter, r *http.Request) {
	if s.camMgr == nil {
		writeJSON(w, http.StatusOK, []camera.CameraSummary{})
		return
	}
	usedMap := map[string]int64{}
	if s.db != nil {
		if m, err := s.db.TotalBytesByCamera(); err == nil {
			usedMap = m
		}
	}
	runtimes := s.camMgr.List()
	summaries := make([]camera.CameraSummary, 0, len(runtimes))
	for _, rt := range runtimes {
		summaries = append(summaries, s.camMgr.Summary(rt, usedMap[rt.Config.ID]))
	}
	writeJSON(w, http.StatusOK, summaries)
}

func (s *Server) handleCameraStatus(w http.ResponseWriter, r *http.Request) {
	if s.camMgr == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "câmera não encontrada"})
		return
	}
	id := r.PathValue("id")
	rt, ok := s.camMgr.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "câmera não encontrada"})
		return
	}
	var used int64
	if s.db != nil {
		if m, err := s.db.TotalBytesByCamera(); err == nil {
			used = m[id]
		}
	}
	writeJSON(w, http.StatusOK, s.camMgr.Summary(rt, used))
}

func (s *Server) handleGetCameraSettings(w http.ResponseWriter, r *http.Request) {
	if s.camMgr == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "câmera não encontrada"})
		return
	}
	id := r.PathValue("id")
	rt, ok := s.camMgr.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "câmera não encontrada"})
		return
	}
	writeJSON(w, http.StatusOK, rt.GetSettings())
}

func (s *Server) handleUpdateCameraSettings(w http.ResponseWriter, r *http.Request) {
	if s.camMgr == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "câmera não encontrada"})
		return
	}
	id := r.PathValue("id")
	var body struct {
		Name                string  `json:"name"`
		Enabled             bool    `json:"enabled"`
		QuotaPct            float64 `json:"quota_pct"`
		SegmentMin          int     `json:"segment_minutes"`
		OfflineAfterSeconds int     `json:"offline_after_seconds"`
	}
	if status, msg := decodeLimitedJSON(r, &body, maxJSONBodyBytes); status != 0 {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}

	updated, err := s.camMgr.ApplySettings(id, database.CameraSettings{
		CameraID:            id,
		Name:                body.Name,
		Enabled:             body.Enabled,
		QuotaPct:            body.QuotaPct,
		SegmentMin:          body.SegmentMin,
		OfflineAfterSeconds: body.OfflineAfterSeconds,
	})
	if err != nil {
		if errors.Is(err, camera.ErrCameraNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleGetStorageSettings(w http.ResponseWriter, r *http.Request) {
	if s.db != nil {
		if saved, err := s.db.GetStorageSettings(); err == nil && saved != nil {
			writeJSON(w, http.StatusOK, saved)
			return
		}
	}
	var maxUsage, targetLow int
	if s.cfg != nil {
		maxUsage = s.cfg.Storage.MaxUsage
		targetLow = s.cfg.Storage.TargetLow
	}
	writeJSON(w, http.StatusOK, database.StorageSettings{
		MaxUsage:  maxUsage,
		TargetLow: targetLow,
	})
}

func (s *Server) handleUpdateStorageSettings(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "banco de dados indisponível"})
		return
	}
	var body struct {
		MaxUsage  int `json:"max_usage"`
		TargetLow int `json:"target_low"`
	}
	if status, msg := decodeLimitedJSON(r, &body, maxJSONBodyBytes); status != 0 {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}
	if body.MaxUsage < 1 || body.MaxUsage > 99 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "max_usage deve estar entre 1 e 99"})
		return
	}
	if body.TargetLow < 1 || body.TargetLow > 99 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target_low deve estar entre 1 e 99"})
		return
	}
	if body.TargetLow >= body.MaxUsage {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target_low deve ser menor que max_usage"})
		return
	}

	settings := database.StorageSettings{
		MaxUsage:  body.MaxUsage,
		TargetLow: body.TargetLow,
		UpdatedAt: time.Now(),
	}
	if err := s.db.UpsertStorageSettings(settings); err != nil {
		log.Printf("[api] erro ao salvar storage_settings: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno ao salvar configurações"})
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// --- Vídeos ---

func (s *Server) handleListVideos(w http.ResponseWriter, r *http.Request) {
	cameraID := strings.TrimSpace(r.URL.Query().Get("camera_id"))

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
		var videos []database.Video
		var err error
		if cameraID != "" {
			videos, err = s.db.ListVideosByCameraAndDate(cameraID, date)
		} else {
			videos, err = s.db.ListVideosByDate(date)
		}
		if err != nil {
			log.Printf("[api] erro ao listar vídeos por data: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno ao listar gravações"})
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

	var videos []database.Video
	var err error
	if cameraID != "" {
		videos, err = s.db.ListVideosByCamera(cameraID, limit, offset)
	} else {
		videos, err = s.db.ListVideos(limit, offset)
	}
	if err != nil {
		log.Printf("[api] erro ao listar vídeos: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno ao listar gravações"})
		return
	}
	writeJSON(w, http.StatusOK, videos)
}

// handleListRecordingDates retorna as datas (YYYY-MM-DD) que possuem gravação, usado para marcar no calendário do frontend quais dias têm vídeo disponível.
func (s *Server) handleListRecordingDates(w http.ResponseWriter, r *http.Request) {
	cameraID := strings.TrimSpace(r.URL.Query().Get("camera_id"))
	var dates []string
	var err error
	if cameraID != "" {
		dates, err = s.db.RecordingDatesByCamera(cameraID)
	} else {
		dates, err = s.db.RecordingDates()
	}
	if err != nil {
		log.Printf("[api] erro ao listar datas de gravação: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno ao listar datas"})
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
		log.Printf("[api] erro ao excluir vídeo id=%d: %v", id, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno ao excluir gravação"})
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
	if s.storage != nil {
		baseDir, errBase := filepath.Abs(s.storage.Dir())
		targetPath, errTarget := filepath.Abs(video.Path)
		if errBase != nil || errTarget != nil {
			http.Error(w, "vídeo não encontrado", http.StatusNotFound)
			return
		}
		rel, errRel := filepath.Rel(baseDir, targetPath)
		if errRel != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			http.Error(w, "vídeo não encontrado", http.StatusNotFound)
			return
		}
	}
	if _, err := os.Stat(video.Path); err != nil {
		http.Error(w, "arquivo não encontrado no disco", http.StatusNotFound)
		return
	}
	http.ServeFile(w, r, video.Path)
}

// --- Live view (HLS & MJPEG) ---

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
	live, mjpeg := s.resolveDefaultLive()
	s.serveLivePlaylist(w, r, live, mjpeg)
}

func (s *Server) handleCameraLivePlaylist(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.camMgr == nil {
		http.NotFound(w, r)
		return
	}
	rt, ok := s.camMgr.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !rt.GetSettings().Enabled || rt.LiveHLS == nil {
		http.Error(w, "stream ao vivo indisponível para esta câmera", http.StatusServiceUnavailable)
		return
	}
	s.serveLivePlaylist(w, r, rt.LiveHLS, rt.LiveMJPEG)
}

func (s *Server) serveLivePlaylist(w http.ResponseWriter, r *http.Request, live *recorder.LiveHLS, mjpeg *recorder.LiveMJPEG) {
	if live == nil {
		http.Error(w, "stream ao vivo indisponível", http.StatusServiceUnavailable)
		return
	}
	// Libera o hub MJPEG ativo antes de abrir o FFmpeg HLS para não exceder
	// o limite de sessões RTSP simultâneas da câmera (recorder + 1 live).
	if !live.IsRunning() && mjpeg != nil {
		mjpeg.Stop()
	}
	if err := live.Touch(); err != nil {
		http.Error(w, "erro ao iniciar stream ao vivo: "+err.Error(), http.StatusInternalServerError)
		return
	}
	hlsDir := live.Dir()
	path := filepath.Join(hlsDir, "live.m3u8")

	// o ffmpeg leva alguns segundos para gerar init.mp4, os primeiros segmentos e uma playlist válida;
	// espera até ~8s respeitando cancelamento do cliente.
	deadline := time.NewTimer(8 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()

	for !hlsPlaylistReady(hlsDir, path) {
		if !live.IsRunning() {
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
	live, _ := s.resolveDefaultLive()
	s.serveLiveSegment(w, r, live)
}

func (s *Server) handleCameraLiveSegment(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.camMgr == nil {
		http.NotFound(w, r)
		return
	}
	rt, ok := s.camMgr.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !rt.GetSettings().Enabled || rt.LiveHLS == nil {
		http.Error(w, "stream ao vivo indisponível para esta câmera", http.StatusServiceUnavailable)
		return
	}
	s.serveLiveSegment(w, r, rt.LiveHLS)
}

func (s *Server) serveLiveSegment(w http.ResponseWriter, r *http.Request, live *recorder.LiveHLS) {
	segment := r.PathValue("segment")
	isValidExt := strings.HasSuffix(segment, ".m4s") || strings.HasSuffix(segment, ".mp4")
	if segment == "" || !isValidExt || strings.Contains(segment, "..") || strings.ContainsAny(segment, "/\\%") || filepath.Base(segment) != segment {
		http.Error(w, "segmento inválido", http.StatusBadRequest)
		return
	}
	if live == nil {
		http.Error(w, "stream ao vivo indisponível", http.StatusServiceUnavailable)
		return
	}
	live.Touch()
	path := filepath.Join(live.Dir(), segment)
	if _, err := os.Stat(path); err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	http.ServeFile(w, r, path)
}

func (s *Server) handleLiveMJPEG(w http.ResponseWriter, r *http.Request) {
	live, mjpeg := s.resolveDefaultLive()
	s.serveLiveMJPEG(w, r, live, mjpeg)
}

func (s *Server) handleCameraLiveMJPEG(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.camMgr == nil {
		http.NotFound(w, r)
		return
	}
	rt, ok := s.camMgr.Get(id)
	if !ok {
		http.NotFound(w, r)
		return
	}
	if !rt.GetSettings().Enabled {
		http.Error(w, "stream ao vivo indisponível para esta câmera", http.StatusServiceUnavailable)
		return
	}
	if rt.Config.Mode == config.CameraModePushIngest {
		s.servePushLiveMJPEG(w, r, rt.PushLive)
		return
	}
	if rt.LiveMJPEG == nil {
		http.Error(w, "stream ao vivo indisponível para esta câmera", http.StatusServiceUnavailable)
		return
	}
	s.serveLiveMJPEG(w, r, rt.LiveHLS, rt.LiveMJPEG)
}

func (s *Server) servePushLiveMJPEG(w http.ResponseWriter, r *http.Request, hub *recorder.PushLiveHub) {
	if hub == nil {
		http.Error(w, "stream ao vivo indisponível", http.StatusServiceUnavailable)
		return
	}
	frames, unsubscribe, err := hub.Subscribe()
	if err != nil {
		if errors.Is(err, recorder.ErrPushLiveUnavailable) || errors.Is(err, recorder.ErrMJPEGClientLimitReached) {
			http.Error(w, err.Error(), http.StatusServiceUnavailable)
			return
		}
		http.Error(w, "erro ao iniciar stream MJPEG", http.StatusInternalServerError)
		return
	}
	defer unsubscribe()
	s.streamMJPEGFrames(w, r, frames, hub.ClientCount())
}

/*
serveLiveMJPEG serve a visualização ao vivo via MJPEG (multipart HTTP),
alternativa mais simples e universalmente compatível ao HLS: sem MediaSource,
sem container de vídeo — só uma sequência de JPEGs que qualquer navegador exibe
direto numa tag <img>. Sem áudio.
Um único processo ffmpeg é compartilhado entre os clientes MJPEG conectados
(respeitando o limite configurado) e encerrado quando o último cliente sai.
*/
func (s *Server) serveLiveMJPEG(w http.ResponseWriter, r *http.Request, live *recorder.LiveHLS, mjpeg *recorder.LiveMJPEG) {
	if mjpeg == nil {
		http.Error(w, "stream ao vivo indisponível", http.StatusServiceUnavailable)
		return
	}
	// Encerra o FFmpeg HLS antes de iniciar MJPEG para liberar a vaga RTSP na câmera.
	if live != nil {
		live.Stop()
	}

	frames, unsubscribe, err := mjpeg.Subscribe()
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
	s.streamMJPEGFrames(w, r, frames, mjpeg.ClientCount())
}

func (s *Server) streamMJPEGFrames(w http.ResponseWriter, r *http.Request, frames <-chan []byte, activeCount int) {
	log.Printf("[live-mjpeg] cliente conectado (%s, ativos=%d)", r.RemoteAddr, activeCount)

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

// --- Ingestão push_ingest (câmeras externas) ---

func extractIngestToken(r *http.Request) string {
	authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(authHeader) >= 7 && strings.EqualFold(authHeader[:7], "Bearer ") {
		return strings.TrimSpace(authHeader[7:])
	}
	return strings.TrimSpace(r.Header.Get("X-Ingest-Token"))
}

func (s *Server) authenticateIngestCamera(w http.ResponseWriter, r *http.Request) (*camera.CameraRuntime, bool) {
	ip := clientIP(r)
	if blocked, retryAfter := s.ingestFailLimiter.IsBlocked(ip); blocked {
		secs := int(retryAfter.Seconds()) + 1
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "muitas tentativas inválidas de ingestão"})
		return nil, false
	}

	if s.camMgr == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "câmera não encontrada"})
		return nil, false
	}
	id := r.PathValue("id")
	rt, ok := s.camMgr.Get(id)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "câmera não encontrada"})
		return nil, false
	}
	if rt.Config.Mode != config.CameraModePushIngest {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "câmera não está configurada em modo push_ingest"})
		return nil, false
	}
	token := extractIngestToken(r)
	if !auth.VerifyIngestToken(token, rt.Config.IngestTokenHash) {
		s.ingestFailLimiter.RecordFailure(ip)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "token de ingestão inválido"})
		return nil, false
	}
	s.ingestFailLimiter.Reset(ip)
	if !rt.GetSettings().Enabled {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "câmera desativada"})
		return nil, false
	}
	return rt, true
}

func (s *Server) handleIngestHeartbeat(w http.ResponseWriter, r *http.Request) {
	rt, ok := s.authenticateIngestCamera(w, r)
	if !ok {
		return
	}

	var tel *camera.HeartbeatTelemetry
	if r.Body != nil {
		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		if err == nil && len(strings.TrimSpace(string(bodyBytes))) > 0 {
			var parsed camera.HeartbeatTelemetry
			if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload de telemetria inválido"})
				return
			}
			if parsed.QueueDepth < 0 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "queue_depth inválido"})
				return
			}
			if parsed.BatteryPct != nil && (*parsed.BatteryPct < 0 || *parsed.BatteryPct > 100) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "battery_pct deve estar entre 0 e 100"})
				return
			}
			if parsed.SourceInfo != "" {
				cleanInfo := strings.Map(func(ch rune) rune {
					if ch < 0x20 || ch == 0x7f {
						return -1
					}
					return ch
				}, strings.TrimSpace(parsed.SourceInfo))
				runes := []rune(cleanInfo)
				if len(runes) > 64 {
					cleanInfo = string(runes[:64])
				}
				parsed.SourceInfo = cleanInfo
			}
			tel = &parsed
		}
	}

	rt.RecordHeartbeatWithTelemetry(time.Now(), tel)

	settings := rt.GetSettings()
	liveViewers := 0
	if rt.PushLive != nil {
		liveViewers = rt.PushLive.ClientCount()
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"status":          "ok",
		"camera_id":       rt.Config.ID,
		"segment_minutes": settings.SegmentMin,
		"live_viewers":    liveViewers,
	})
}

func (s *Server) handleIngestSegment(w http.ResponseWriter, r *http.Request) {
	rt, ok := s.authenticateIngestCamera(w, r)
	if !ok {
		return
	}
	if s.storage == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "storage indisponível"})
		return
	}

	filename := strings.TrimSpace(r.URL.Query().Get("filename"))
	if filename == "" {
		filename = strings.TrimSpace(r.Header.Get("X-Segment-Filename"))
	}
	if filename == "" {
		filename = time.Now().Format("2006-01-02_15-04-05") + ".mp4"
	}

	maxMB := rt.Config.MaxSegmentMB
	if maxMB <= 0 {
		maxMB = 256
	}
	maxBytes := int64(maxMB) * 1024 * 1024

	res, err := s.storage.IngestSegment(rt.Config.ID, filename, r.Body, maxBytes)
	if err != nil {
		switch {
		case errors.Is(err, storage.ErrSegmentTooLarge):
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": err.Error()})
		case errors.Is(err, storage.ErrInvalidFilename), errors.Is(err, storage.ErrEmptySegment), errors.Is(err, storage.ErrInvalidMedia):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		default:
			log.Printf("[api] erro ao ingerir segmento (%s): %v", rt.Config.ID, err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "erro interno ao processar segmento"})
		}
		return
	}

	rt.RecordHeartbeat(time.Now())
	statusCode := http.StatusCreated
	if res.Duplicate {
		statusCode = http.StatusOK
	}
	writeJSON(w, statusCode, res)
}

func (s *Server) handleIngestLive(w http.ResponseWriter, r *http.Request) {
	rt, ok := s.authenticateIngestCamera(w, r)
	if !ok {
		return
	}
	if rt.PushLive == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "live push indisponível"})
		return
	}

	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type inválido"})
		return
	}

	switch strings.ToLower(mediaType) {
	case "image/jpeg":
		payload, err := io.ReadAll(io.LimitReader(r.Body, recorder.MaxPushFrameBytes+1))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "erro ao ler frame JPEG"})
			return
		}
		if len(payload) > recorder.MaxPushFrameBytes {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": recorder.ErrPushFrameTooLarge.Error()})
			return
		}
		if err := rt.PushLive.PublishFrame(payload); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		rt.RecordHeartbeat(time.Now())
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})

	case "multipart/x-mixed-replace":
		boundary := params["boundary"]
		if boundary == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "boundary multipart ausente"})
			return
		}
		doneStream, err := rt.PushLive.BeginStream()
		if err != nil {
			if errors.Is(err, recorder.ErrPushStreamAlreadyActive) {
				writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
				return
			}
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		defer doneStream()

		now := time.Now()
		rt.RecordHeartbeat(now)
		lastHB := now

		mr := multipart.NewReader(r.Body, boundary)
		for {
			part, err := mr.NextPart()
			if err != nil {
				break
			}
			payload, readErr := io.ReadAll(io.LimitReader(part, recorder.MaxPushFrameBytes+1))
			_ = part.Close()
			if readErr != nil {
				break
			}
			if len(payload) == 0 {
				continue
			}
			if len(payload) > recorder.MaxPushFrameBytes {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": recorder.ErrPushFrameTooLarge.Error()})
				return
			}
			if err := rt.PushLive.PublishFrame(payload); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if time.Since(lastHB) >= 5*time.Second {
				now = time.Now()
				rt.RecordHeartbeat(now)
				lastHB = now
			}
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})

	default:
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "use image/jpeg ou multipart/x-mixed-replace"})
	}
}
