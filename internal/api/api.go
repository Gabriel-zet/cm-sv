package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"camera-server/internal/auth"
	"camera-server/internal/config"
	"camera-server/internal/database"
	"camera-server/internal/monitor"
	"camera-server/internal/recorder"
	"camera-server/internal/storage"
)

const defaultMaxMJPEGClients = 2

type mjpegSession struct {
	cancel context.CancelFunc
	done   chan struct{}
}

type Server struct {
	cfg      *config.Config
	db       *database.DB
	storage  *storage.Manager
	recorder *recorder.Recorder
	live     *recorder.LiveHLS
	authMgr  *auth.Manager
	frontend string
	mjpegSem chan struct{}

	mjpegMu     sync.Mutex
	mjpegSeq    uint64
	mjpegActive map[uint64]mjpegSession
}

func NewServer(cfg *config.Config, db *database.DB, st *storage.Manager, rec *recorder.Recorder, live *recorder.LiveHLS, authMgr *auth.Manager, frontendDir string) *Server {
	return &Server{
		cfg:         cfg,
		db:          db,
		storage:     st,
		recorder:    rec,
		live:        live,
		authMgr:     authMgr,
		frontend:    frontendDir,
		mjpegSem:    make(chan struct{}, defaultMaxMJPEGClients),
		mjpegActive: make(map[uint64]mjpegSession),
	}
}

func (s *Server) registerMJPEG(cancel context.CancelFunc, done chan struct{}) uint64 {
	s.mjpegMu.Lock()
	defer s.mjpegMu.Unlock()
	if s.mjpegActive == nil {
		s.mjpegActive = make(map[uint64]mjpegSession)
	}
	s.mjpegSeq++
	id := s.mjpegSeq
	s.mjpegActive[id] = mjpegSession{cancel: cancel, done: done}
	return id
}

func (s *Server) unregisterMJPEG(id uint64) {
	s.mjpegMu.Lock()
	delete(s.mjpegActive, id)
	s.mjpegMu.Unlock()
}

func (s *Server) stopAllMJPEG() {
	s.mjpegMu.Lock()
	sessions := make([]mjpegSession, 0, len(s.mjpegActive))
	for _, sess := range s.mjpegActive {
		sessions = append(sessions, sess)
	}
	s.mjpegMu.Unlock()

	for _, sess := range sessions {
		sess.cancel()
	}
	for _, sess := range sessions {
		<-sess.done
	}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	// autenticação (públicas)
	mux.HandleFunc("POST /api/login", s.handleLogin)
	mux.HandleFunc("POST /api/logout", s.handleLogout)

	// rotas protegidas
	protected := http.NewServeMux()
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
	mux.Handle("/api/status", s.authMgr.Middleware(protected))
	mux.Handle("/api/videos", s.authMgr.Middleware(protected))
	mux.Handle("/api/videos/", s.authMgr.Middleware(protected))
	mux.Handle("/api/wake", s.authMgr.Middleware(protected))
	mux.Handle("/stream/", s.authMgr.Middleware(protected))
	mux.Handle("/camera/", s.authMgr.Middleware(protected))

	// frontend estático (a própria página de login também fica aqui o JS do frontend trata o redirecionamento se não autenticado)
	mux.Handle("/", http.FileServer(http.Dir(s.frontend)))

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
	s.authMgr.SetCookie(w, token)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie("camera_session"); err == nil {
		s.authMgr.Logout(cookie.Value)
	}
	s.authMgr.ClearCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// --- Status ---

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	recStatus := s.recorder.GetStatus()
	usage, _ := s.storage.DiskUsage()
	latest, _ := s.db.LatestVideo()
	cameraOnline := monitor.CameraReachable(s.cfg.Camera.RTSP)
	memUsage := monitor.GetMemoryUsage()
	cpuUsage := monitor.GetCPUUsage()
	cleanupEstimate := s.storage.EstimateCleanup()

	resp := map[string]interface{}{
		"camera_online":    cameraOnline,
		"recording":        recStatus,
		"disk_usage":       usage,
		"memory_usage":     memUsage,
		"cpu_usage":        cpuUsage,
		"cleanup_estimate": cleanupEstimate,
		"latest_video":     latest,
		"live_streaming":   s.live.IsRunning(),
	}
	writeJSON(w, http.StatusOK, resp)
}

// --- Vídeos ---

func (s *Server) handleListVideos(w http.ResponseWriter, r *http.Request) {
	// se "date" for informado (formato YYYY-MM-DD), filtra gravações desse dia
	if date := r.URL.Query().Get("date"); date != "" {
		videos, err := s.db.ListVideosByDate(date)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, videos)
		return
	}

	limit := 50
	offset := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	if v := r.URL.Query().Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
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
	// Libera conexões MJPEG ativas antes de abrir o FFmpeg HLS para não exceder
	// o limite de sessões RTSP simultâneas da câmera (recorder + 1 live).
	if !s.live.IsRunning() {
		s.stopAllMJPEG()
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

alternativa mais simples e universalmente compatível ao HLS: sem HLS.js,
sem MediaSource, sem container de vídeo — só uma sequência de JPEGs que
qualquer navegador exibe direto numa tag <img>. Sem áudio.
Um processo ffmpeg é criado por conexão e encerrado quando o cliente sai.
*/
func (s *Server) handleLiveMJPEG(w http.ResponseWriter, r *http.Request) {
	if s.mjpegSem != nil {
		select {
		case s.mjpegSem <- struct{}{}:
			defer func() { <-s.mjpegSem }()
		default:
			http.Error(w, "limite de transmissões ao vivo atingido, tente novamente em instantes", http.StatusServiceUnavailable)
			return
		}
	}

	// Encerra o FFmpeg HLS antes de iniciar MJPEG para liberar a vaga RTSP na câmera.
	if s.live != nil {
		s.live.Stop()
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	done := make(chan struct{})
	sessionID := s.registerMJPEG(cancel, done)
	defer func() {
		s.unregisterMJPEG(sessionID)
		close(done)
	}()

	args := []string{
		"-rtsp_transport", "tcp",
		"-timeout", "10000000",
		"-fflags", "+genpts",
		"-i", s.cfg.Camera.RTSP,
		"-vf", "scale=-2:480,fps=8",
		"-q:v", "5",
		"-f", "mpjpeg",
		"-boundary_tag", "ffmpeg",
		"pipe:1",
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid:   true,
		Pdeathsig: syscall.SIGTERM,
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	}
	cmd.WaitDelay = 2 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		http.Error(w, "erro ao preparar stream MJPEG", http.StatusInternalServerError)
		return
	}

	if err := cmd.Start(); err != nil {
		log.Printf("[live-mjpeg] erro ao iniciar ffmpeg: %v", err)
		http.Error(w, "erro ao iniciar stream MJPEG", http.StatusInternalServerError)
		return
	}

	pid := cmd.Process.Pid
	log.Printf("[live-mjpeg] ffmpeg iniciado (pid=%d) para %s", pid, r.RemoteAddr)

	killTimerStop := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			timer := time.NewTimer(2 * time.Second)
			defer timer.Stop()
			select {
			case <-timer.C:
				_ = syscall.Kill(-pid, syscall.SIGKILL)
			case <-killTimerStop:
			}
		case <-killTimerStop:
		}
	}()

	w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=ffmpeg")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	buf := make([]byte, 32*1024)
	for {
		n, readErr := stdout.Read(buf)
		if n > 0 {
			if _, writeErr := w.Write(buf[:n]); writeErr != nil {
				cancel()
				break // cliente desconectou
			}
			if canFlush {
				flusher.Flush()
			}
		}
		if readErr != nil {
			break
		}
	}

	cancel()
	_ = cmd.Wait()
	close(killTimerStop)
	log.Printf("[live-mjpeg] conexão encerrada (%s)", r.RemoteAddr)
}
