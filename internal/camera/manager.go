package camera

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"camera-server/internal/config"
	"camera-server/internal/database"
	"camera-server/internal/monitor"
	"camera-server/internal/recorder"
)

const defaultMaxMJPEGClients = 2

var ErrCameraNotFound = errors.New("câmera não encontrada")

type HeartbeatTelemetry struct {
	QueueDepth int    `json:"queue_depth,omitempty"`
	BatteryPct *int   `json:"battery_pct,omitempty"`
	SourceInfo string `json:"source_info,omitempty"`
}

type CameraRuntime struct {
	Config    config.CameraConfig
	Recorder  *recorder.Recorder
	LiveHLS   *recorder.LiveHLS
	LiveMJPEG *recorder.LiveMJPEG
	PushLive  *recorder.PushLiveHub

	mu        sync.RWMutex
	Settings  database.CameraSettings
	lastSeen  time.Time
	telemetry *HeartbeatTelemetry
}

func (rt *CameraRuntime) GetSettings() database.CameraSettings {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.Settings
}

func (rt *CameraRuntime) SetSettings(s database.CameraSettings) {
	rt.mu.Lock()
	rt.Settings = s
	rt.mu.Unlock()
}

func (rt *CameraRuntime) RecordHeartbeat(at time.Time) {
	rt.RecordHeartbeatWithTelemetry(at, nil)
}

func (rt *CameraRuntime) RecordHeartbeatWithTelemetry(at time.Time, tel *HeartbeatTelemetry) {
	if at.IsZero() {
		at = time.Now()
	}
	rt.mu.Lock()
	rt.lastSeen = at
	if tel != nil {
		cp := *tel
		if tel.BatteryPct != nil {
			b := *tel.BatteryPct
			cp.BatteryPct = &b
		}
		rt.telemetry = &cp
	}
	rt.mu.Unlock()
}

func (rt *CameraRuntime) Telemetry() *HeartbeatTelemetry {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	if rt.telemetry == nil {
		return nil
	}
	cp := *rt.telemetry
	if rt.telemetry.BatteryPct != nil {
		b := *rt.telemetry.BatteryPct
		cp.BatteryPct = &b
	}
	return &cp
}

func (rt *CameraRuntime) LastSeen() time.Time {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return rt.lastSeen
}

type CameraSummary struct {
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	Mode                string              `json:"mode"`
	Enabled             bool                `json:"enabled"`
	Online              bool                `json:"online"`
	QuotaPct            float64             `json:"quota_pct"`
	SegmentMin          int                 `json:"segment_minutes"`
	OfflineAfterSeconds int                 `json:"offline_after_seconds"`
	UsedBytes           int64               `json:"used_bytes"`
	LastSeen            *time.Time          `json:"last_seen,omitempty"`
	Telemetry           *HeartbeatTelemetry `json:"telemetry,omitempty"`
	LiveStreaming       bool                `json:"live_streaming"`
	LiveMJPEGClients    int                 `json:"live_mjpeg_clients"`
	Recording           recorder.Status     `json:"recording"`
	LatestVideo         *database.Video     `json:"latest_video,omitempty"`
}

type Manager struct {
	db            *database.DB
	recordingsDir string
	hlsDir        string
	logsDir       string

	mu       sync.Mutex
	started  bool
	order    []*CameraRuntime
	byID     map[string]*CameraRuntime
}

func NewManager(cfg *config.Config, db *database.DB, recordingsDir, hlsDir, logsDir string) (*Manager, error) {
	if cfg == nil {
		return nil, errors.New("configuração não informada")
	}
	cfgCopy := *cfg
	cfgCopy.Normalize()

	m := &Manager{
		db:            db,
		recordingsDir: recordingsDir,
		hlsDir:        hlsDir,
		logsDir:       logsDir,
		byID:          make(map[string]*CameraRuntime, len(cfgCopy.Cameras)),
	}

	for _, dir := range []string{recordingsDir, hlsDir, logsDir} {
		if dir != "" {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return nil, fmt.Errorf("erro ao criar diretório %s: %w", dir, err)
			}
		}
	}

	for i, cam := range cfgCopy.Cameras {
		initial := database.CameraSettings{
			CameraID:            cam.ID,
			Name:                cam.Name,
			Enabled:             cam.IsEnabled(),
			QuotaPct:            cam.QuotaPct,
			SegmentMin:          cfgCopy.Storage.SegmentMin,
			OfflineAfterSeconds: cam.OfflineAfterSeconds,
			UpdatedAt:           time.Now(),
		}
		if initial.SegmentMin <= 0 {
			initial.SegmentMin = 10
		}
		if initial.OfflineAfterSeconds <= 0 {
			initial.OfflineAfterSeconds = 90
		}

		effective := initial
		if db != nil {
			if err := db.SeedCameraSettings(initial); err != nil {
				return nil, fmt.Errorf("erro ao inicializar configurações da câmera %s: %w", cam.ID, err)
			}
			loaded, err := db.GetCameraSettings(cam.ID)
			if err != nil {
				return nil, fmt.Errorf("erro ao carregar configurações da câmera %s: %w", cam.ID, err)
			}
			if loaded != nil {
				effective = *loaded
			}
		}

		camRecDir := filepath.Join(recordingsDir, cam.ID)
		camHLSDir := hlsDir
		camLogPath := filepath.Join(logsDir, "ffmpeg.log")
		camLiveLogPath := filepath.Join(logsDir, "ffmpeg-live.log")
		if i > 0 {
			camHLSDir = filepath.Join(hlsDir, cam.ID)
			camLogPath = filepath.Join(logsDir, fmt.Sprintf("ffmpeg-%s.log", cam.ID))
			camLiveLogPath = filepath.Join(logsDir, fmt.Sprintf("ffmpeg-live-%s.log", cam.ID))
		}

		rt := &CameraRuntime{
			Config:   cam,
			Settings: effective,
		}
		if cam.Mode == config.CameraModeRTSPPull && cam.RTSP != "" {
			rec := recorder.New(cam.RTSP, camRecDir, effective.SegmentMin, camLogPath)
			rec.SetFilenamePrefix(cam.ID + "_")
			rt.Recorder = rec
			rt.LiveHLS = recorder.NewLiveHLS(cam.RTSP, camHLSDir, camLiveLogPath)
			rt.LiveMJPEG = recorder.NewLiveMJPEG(cam.RTSP, defaultMaxMJPEGClients)
		} else if cam.Mode == config.CameraModePushIngest {
			rt.PushLive = recorder.NewPushLiveHub(defaultMaxMJPEGClients)
		}

		m.order = append(m.order, rt)
		m.byID[cam.ID] = rt
	}

	return m, nil
}

func (m *Manager) StartAll() {
	m.mu.Lock()
	m.started = true
	runtimes := append([]*CameraRuntime(nil), m.order...)
	m.mu.Unlock()

	for _, rt := range runtimes {
		s := rt.GetSettings()
		if s.Enabled && rt.Config.Mode == config.CameraModeRTSPPull && rt.Recorder != nil {
			rt.Recorder.Start()
		}
	}
}

func (m *Manager) StopAllLive() {
	m.mu.Lock()
	runtimes := append([]*CameraRuntime(nil), m.order...)
	m.mu.Unlock()

	for _, rt := range runtimes {
		if rt.LiveMJPEG != nil {
			rt.LiveMJPEG.Stop()
		}
		if rt.LiveHLS != nil {
			rt.LiveHLS.Stop()
		}
		if rt.PushLive != nil {
			rt.PushLive.Stop()
		}
	}
}

func (m *Manager) StopAll() {
	m.mu.Lock()
	m.started = false
	runtimes := append([]*CameraRuntime(nil), m.order...)
	m.mu.Unlock()

	for _, rt := range runtimes {
		if rt.LiveMJPEG != nil {
			rt.LiveMJPEG.Stop()
		}
		if rt.LiveHLS != nil {
			rt.LiveHLS.Stop()
		}
		if rt.PushLive != nil {
			rt.PushLive.Stop()
		}
		if rt.Recorder != nil {
			rt.Recorder.Stop()
		}
	}
}

func (m *Manager) Default() *CameraRuntime {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.order) == 0 {
		return nil
	}
	return m.order[0]
}

func (m *Manager) Get(id string) (*CameraRuntime, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt, ok := m.byID[id]
	return rt, ok
}

func (m *Manager) List() []*CameraRuntime {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*CameraRuntime, len(m.order))
	copy(out, m.order)
	return out
}

func (m *Manager) ApplySettings(id string, updated database.CameraSettings) (database.CameraSettings, error) {
	m.mu.Lock()
	rt, ok := m.byID[id]
	if !ok {
		m.mu.Unlock()
		return database.CameraSettings{}, ErrCameraNotFound
	}

	updated.CameraID = id
	updated.Name = strings.TrimSpace(updated.Name)
	if updated.Name == "" {
		m.mu.Unlock()
		return database.CameraSettings{}, errors.New("nome da câmera não pode ser vazio")
	}
	if updated.QuotaPct < 0 || updated.QuotaPct > 100 {
		m.mu.Unlock()
		return database.CameraSettings{}, errors.New("quota_pct deve estar entre 0 e 100")
	}
	if updated.SegmentMin < 1 || updated.SegmentMin > 1440 {
		m.mu.Unlock()
		return database.CameraSettings{}, errors.New("segment_minutes deve estar entre 1 e 1440")
	}
	if updated.OfflineAfterSeconds < 5 || updated.OfflineAfterSeconds > 86400 {
		m.mu.Unlock()
		return database.CameraSettings{}, errors.New("offline_after_seconds deve estar entre 5 e 86400")
	}
	if rt.Config.Mode == config.CameraModePushIngest && updated.Enabled && strings.TrimSpace(rt.Config.IngestTokenHash) == "" {
		m.mu.Unlock()
		return database.CameraSettings{}, errors.New("câmera push_ingest requer ingest_token_hash configurado no config.json antes de ser habilitada")
	}
	if rt.Config.Mode == config.CameraModeRTSPPull && updated.Enabled && strings.TrimSpace(rt.Config.RTSP) == "" {
		m.mu.Unlock()
		return database.CameraSettings{}, errors.New("câmera rtsp_pull requer rtsp configurado no config.json antes de ser habilitada")
	}

	totalQuota := updated.QuotaPct
	for _, other := range m.order {
		if other.Config.ID == id {
			continue
		}
		totalQuota += other.GetSettings().QuotaPct
	}
	if totalQuota > 100.0001 {
		m.mu.Unlock()
		return database.CameraSettings{}, fmt.Errorf("soma das cotas das câmeras (%.1f%%) excede 100%%", totalQuota)
	}

	updated.UpdatedAt = time.Now()
	if m.db != nil {
		if err := m.db.UpsertCameraSettings(updated); err != nil {
			m.mu.Unlock()
			return database.CameraSettings{}, fmt.Errorf("erro ao salvar configurações no banco: %w", err)
		}
	}

	prev := rt.GetSettings()
	rt.SetSettings(updated)
	started := m.started
	m.mu.Unlock()

	if rt.Config.Mode == config.CameraModeRTSPPull {
		if rt.Recorder != nil {
			rt.Recorder.SetSegmentMin(updated.SegmentMin)
		}
		if !updated.Enabled {
			if rt.LiveMJPEG != nil {
				rt.LiveMJPEG.Stop()
			}
			if rt.LiveHLS != nil {
				rt.LiveHLS.Stop()
			}
			if rt.Recorder != nil {
				rt.Recorder.Stop()
			}
		} else if started && rt.Recorder != nil {
			if prev.Enabled && prev.SegmentMin != updated.SegmentMin {
				rt.Recorder.Stop()
			}
			rt.Recorder.Start()
		}
	} else if rt.Config.Mode == config.CameraModePushIngest && !updated.Enabled && rt.PushLive != nil {
		rt.PushLive.Stop()
	}

	return updated, nil
}

func (m *Manager) IsOnline(rt *CameraRuntime) bool {
	if rt == nil {
		return false
	}
	s := rt.GetSettings()
	if !s.Enabled {
		return false
	}
	if rt.Config.Mode == config.CameraModePushIngest {
		last := rt.LastSeen()
		if last.IsZero() {
			return false
		}
		window := time.Duration(s.OfflineAfterSeconds) * time.Second
		if window <= 0 {
			window = 90 * time.Second
		}
		return time.Since(last) <= window
	}
	if strings.TrimSpace(rt.Config.RTSP) == "" {
		return false
	}
	return monitor.CameraReachable(rt.Config.RTSP)
}

func (m *Manager) Summary(rt *CameraRuntime, usedBytes int64) CameraSummary {
	s := rt.GetSettings()
	var recStatus recorder.Status
	if rt.Recorder != nil {
		recStatus = rt.Recorder.GetStatus()
	}
	liveStreaming := (rt.LiveHLS != nil && rt.LiveHLS.IsRunning()) ||
		(rt.LiveMJPEG != nil && rt.LiveMJPEG.IsRunning()) ||
		(rt.PushLive != nil && rt.PushLive.IsLive())
	mjpegClients := 0
	if rt.LiveMJPEG != nil {
		mjpegClients += rt.LiveMJPEG.ClientCount()
	}
	if rt.PushLive != nil {
		mjpegClients += rt.PushLive.ClientCount()
	}
	var latest *database.Video
	if m.db != nil {
		latest, _ = m.db.LatestVideoByCamera(rt.Config.ID)
	}
	var lastSeenPtr *time.Time
	if ls := rt.LastSeen(); !ls.IsZero() {
		copyTS := ls
		lastSeenPtr = &copyTS
	}

	return CameraSummary{
		ID:                  rt.Config.ID,
		Name:                s.Name,
		Mode:                rt.Config.Mode,
		Enabled:             s.Enabled,
		Online:              m.IsOnline(rt),
		QuotaPct:            s.QuotaPct,
		SegmentMin:          s.SegmentMin,
		OfflineAfterSeconds: s.OfflineAfterSeconds,
		UsedBytes:           usedBytes,
		LastSeen:            lastSeenPtr,
		Telemetry:           rt.Telemetry(),
		LiveStreaming:       liveStreaming,
		LiveMJPEGClients:    mjpegClients,
		Recording:           recStatus,
		LatestVideo:         latest,
	}
}
