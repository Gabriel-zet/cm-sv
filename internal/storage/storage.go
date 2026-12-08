package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"camera-server/internal/database"
)

const fallbackDefaultCameraID = "camera-01"

type Manager struct {
	dir             string
	db              *database.DB
	maxUsage        int // % - dispara limpeza
	targetLow       int // % - meta após limpeza
	segmentMinutes  int // duração de cada segmento gravado, para estimar taxa de crescimento
	mu              sync.RWMutex
	defaultCameraID string
	diskUsageFn     func() (DiskUsage, error)
}

func New(dir string, db *database.DB, maxUsage, targetLow, segmentMinutes int) *Manager {
	return &Manager{
		dir:             dir,
		db:              db,
		maxUsage:        maxUsage,
		targetLow:       targetLow,
		segmentMinutes:  segmentMinutes,
		defaultCameraID: fallbackDefaultCameraID,
	}
}

func (m *Manager) SetDefaultCameraID(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	m.mu.Lock()
	m.defaultCameraID = id
	m.mu.Unlock()
}

func (m *Manager) getDefaultCameraID() string {
	m.mu.RLock()
	id := m.defaultCameraID
	m.mu.RUnlock()
	if id == "" {
		return fallbackDefaultCameraID
	}
	return id
}

func (m *Manager) RecordingsDirForCamera(cameraID string) string {
	return filepath.Join(m.dir, cameraID)
}

type DiskUsage struct {
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	FreeBytes  uint64  `json:"free_bytes"`
	UsedPct    float64 `json:"used_pct"`
}

// DiskUsage retorna o uso atual do disco aponta erro para win, feito para linux
func (m *Manager) DiskUsage() (DiskUsage, error) {
	if m.diskUsageFn != nil {
		return m.diskUsageFn()
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(m.dir, &stat); err != nil { // uso para linux pode apontar erro no win
		return DiskUsage{}, fmt.Errorf("erro ao obter uso de disco: %w", err)
	}
	total := stat.Blocks * uint64(stat.Bsize)
	free := stat.Bavail * uint64(stat.Bsize)
	used := total - free
	pct := 0.0
	if total > 0 {
		pct = float64(used) / float64(total) * 100
	}
	return DiskUsage{TotalBytes: total, UsedBytes: used, FreeBytes: free, UsedPct: pct}, nil
}

// RunIndexer varre o diretório periodicamente procurando arquivos .mp4 que ainda não estão no banco e os indexa (calculando duração via ffprobe).
func (m *Manager) RunIndexer(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		m.indexOnce()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) indexOnce() {
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		log.Printf("[storage] erro ao listar diretório: %v", err)
		return
	}

	const segmentGuard = 20 * time.Second
	segMin := m.segmentMinutes
	if segMin <= 0 {
		segMin = 10
	}
	staleBrokenWindow := time.Duration(segMin+2) * time.Minute
	defCamID := m.getDefaultCameraID()

	for _, entry := range entries {
		if entry.IsDir() {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "tmp" {
				continue
			}
			subDir := filepath.Join(m.dir, name)
			subEntries, err := os.ReadDir(subDir)
			if err != nil {
				log.Printf("[storage] erro ao listar diretório de câmera %s: %v", name, err)
				continue
			}
			for _, sub := range subEntries {
				if sub.IsDir() || !strings.HasSuffix(sub.Name(), ".mp4") {
					continue
				}
				m.indexFile(sub, subDir, name, segmentGuard, staleBrokenWindow)
			}
			continue
		}

		if !strings.HasSuffix(entry.Name(), ".mp4") {
			continue
		}
		m.indexFile(entry, m.dir, defCamID, segmentGuard, staleBrokenWindow)
	}

	m.reconcileMissingFiles()
}

func (m *Manager) indexFile(entry os.DirEntry, dir, cameraID string, segmentGuard, staleBrokenWindow time.Duration) {
	filename := entry.Name()

	exists, err := m.db.ExistsByFilename(filename)
	if err != nil {
		log.Printf("[storage] erro ao checar existência de %s: %v", filename, err)
		return
	}
	if exists {
		return
	}

	info, err := entry.Info()
	if err != nil || info.Size() == 0 {
		return
	}
	age := time.Since(info.ModTime())
	if age < segmentGuard {
		return
	}

	fullPath := filepath.Join(dir, filename)
	duration, probeOK := probeDuration(fullPath)
	if !probeOK && age < staleBrokenWindow {
		// Segmento ainda aberto pelo FFmpeg (ex.: sem moov atom); aguarda finalizar.
		return
	}
	createdAt := parseTimestampFromFilename(filename, info.ModTime())

	_, err = m.db.InsertVideo(&database.Video{
		CameraID:  cameraID,
		Filename:  filename,
		Path:      fullPath,
		CreatedAt: createdAt,
		Duration:  duration,
		Size:      info.Size(),
		Status:    "complete",
	})
	if err != nil {
		log.Printf("[storage] erro ao indexar %s: %v", filename, err)
		return
	}
	log.Printf("[storage] indexado (%s): %s (%.1fMB, %ds)", cameraID, filename, float64(info.Size())/1024/1024, duration)
}

func (m *Manager) reconcileMissingFiles() {
	active, err := m.db.ListActiveVideos()
	if err != nil {
		log.Printf("[storage] erro ao listar vídeos ativos para reconciliação: %v", err)
		return
	}
	for _, v := range active {
		if _, err := os.Stat(v.Path); os.IsNotExist(err) {
			if markErr := m.db.MarkDeleted(v.ID); markErr == nil {
				log.Printf("[storage] arquivo ausente reconciliado como removido: %s", v.Filename)
			}
		}
	}
}

// parseTimestampFromFilename extrai data/hora do sufixo YYYY-MM-DD_HH-MM-SS.mp4 (legado ou com prefixo <camera_id>_).
func parseTimestampFromFilename(filename string, fallback time.Time) time.Time {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	const tsLen = len("2006-01-02_15-04-05")
	if len(base) < tsLen {
		return fallback
	}
	if len(base) > tsLen && base[len(base)-tsLen-1] != '_' {
		return fallback
	}
	tsPart := base[len(base)-tsLen:]
	t, err := time.ParseInLocation("2006-01-02_15-04-05", tsPart, time.Local)
	if err != nil {
		return fallback
	}
	return t
}

func probeDuration(path string) (int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "ffprobe",
		"-v", "error",
		"-show_entries", "format=duration",
		"-of", "json",
		path,
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return 0, false
	}

	var result struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		return 0, false
	}
	d, err := strconv.ParseFloat(result.Format.Duration, 64)
	if err != nil || d < 0 {
		return 0, false
	}
	return int(d), true
}

func (m *Manager) effectiveRetentionSettings() (maxUsage, targetLow int) {
	maxUsage = m.maxUsage
	targetLow = m.targetLow
	if m.db == nil {
		return maxUsage, targetLow
	}
	s, err := m.db.GetStorageSettings()
	if err == nil && s != nil && s.MaxUsage >= 1 && s.MaxUsage <= 99 && s.TargetLow >= 1 && s.TargetLow < s.MaxUsage {
		return s.MaxUsage, s.TargetLow
	}
	return maxUsage, targetLow
}

// RunCleanupLoop verifica periodicamente o uso de disco e aplica a política de retenção respeitando cotas garantidas por câmera.
func (m *Manager) RunCleanupLoop(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		m.cleanupOnce()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (m *Manager) cleanupOnce() {
	usage, err := m.DiskUsage()
	if err != nil {
		log.Printf("[storage] erro ao verificar disco: %v", err)
		return
	}
	maxUsage, targetLow := m.effectiveRetentionSettings()
	if usage.UsedPct < float64(maxUsage) {
		return
	}

	log.Printf("[storage] uso de disco em %.1f%% (limite %d%%), iniciando limpeza (meta: %d%%)", usage.UsedPct, maxUsage, targetLow)

	for usage.UsedPct > float64(targetLow) {
		victim, err := m.selectNextCleanupVictim(usage, maxUsage)
		if err != nil || victim == nil {
			log.Printf("[storage] nenhum vídeo restante para limpeza")
			break
		}
		if err := m.DeleteVideo(victim.ID); err != nil {
			log.Printf("[storage] erro ao excluir %s: %v", victim.Filename, err)
			break
		}
		log.Printf("[storage] excluído por política de retenção (%s): %s", victim.CameraID, victim.Filename)

		usage, err = m.DiskUsage()
		if err != nil {
			break
		}
	}
}

func (m *Manager) selectNextCleanupVictim(usage DiskUsage, maxUsage int) (*database.Video, error) {
	settingsList, err := m.db.ListCameraSettings()
	if err == nil && len(settingsList) > 0 && usage.TotalBytes > 0 {
		quotaMap := make(map[string]float64, len(settingsList))
		for _, s := range settingsList {
			quotaMap[s.CameraID] = s.QuotaPct
		}
		usedByCam, err := m.db.TotalBytesByCamera()
		if err == nil {
			budgetBytes := float64(usage.TotalBytes) * float64(maxUsage) / 100.0
			var bestCandidate *database.Video
			for camID, usedBytes := range usedByCam {
				if usedBytes <= 0 {
					continue
				}
				quotaPct := quotaMap[camID]
				quotaBytes := budgetBytes * quotaPct / 100.0
				if float64(usedBytes) <= quotaBytes {
					continue
				}
				oldestForCam, err := m.db.OldestVideosByCamera(camID, 1)
				if err != nil || len(oldestForCam) == 0 {
					continue
				}
				cand := oldestForCam[0]
				if bestCandidate == nil || cand.CreatedAt.Before(bestCandidate.CreatedAt) {
					c := cand
					bestCandidate = &c
				}
			}
			if bestCandidate != nil {
				return bestCandidate, nil
			}
		}
	}

	// Fallback seguro: se nenhuma câmera excedeu a cota garantida (ou sem cotas), remove o vídeo mais antigo globalmente.
	oldest, err := m.db.OldestVideos(1)
	if err != nil || len(oldest) == 0 {
		return nil, err
	}
	v := oldest[0]
	return &v, nil
}

// DeleteVideo remove o arquivo físico e marca o registro como deletado no banco.
func (m *Manager) DeleteVideo(id int64) error {
	v, err := m.db.GetVideo(id)
	if err != nil {
		return err
	}
	if err := os.Remove(v.Path); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("erro ao remover arquivo: %w", err)
	}
	return m.db.MarkDeleted(id)
}

// CleanupEstimate estima quanto tempo falta até o disco atingir o limite que dispara a limpeza automática, com base na taxa de gravação recente.
type CleanupEstimate struct {
	Available    bool   `json:"available"`
	SecondsUntil int64  `json:"seconds_until"`
	Message      string `json:"message,omitempty"`
}

func (m *Manager) EstimateCleanup() CleanupEstimate {
	usage, err := m.DiskUsage()
	if err != nil {
		return CleanupEstimate{Available: false, Message: "não foi possível ler o disco"}
	}
	maxUsage, _ := m.effectiveRetentionSettings()

	if usage.UsedPct >= float64(maxUsage) {
		return CleanupEstimate{Available: true, SecondsUntil: 0, Message: "limpeza deve ocorrer no próximo ciclo"}
	}

	avgSize, err := m.db.AverageRecentVideoSize(5)
	if err != nil || avgSize <= 0 || m.segmentMinutes <= 0 {
		return CleanupEstimate{Available: false, Message: "sem dados suficientes de gravação ainda"}
	}

	bytesPerSecond := avgSize / float64(m.segmentMinutes*60)
	if bytesPerSecond <= 0 {
		return CleanupEstimate{Available: false, Message: "taxa de gravação indisponível"}
	}

	thresholdBytes := float64(usage.TotalBytes) * float64(maxUsage) / 100
	remainingBytes := thresholdBytes - float64(usage.UsedBytes)
	if remainingBytes <= 0 {
		return CleanupEstimate{Available: true, SecondsUntil: 0, Message: "limpeza deve ocorrer no próximo ciclo"}
	}

	secondsUntil := int64(remainingBytes / bytesPerSecond)
	return CleanupEstimate{Available: true, SecondsUntil: secondsUntil}
}
