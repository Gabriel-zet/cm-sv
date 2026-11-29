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
	"syscall"
	"time"

	"camera-server/internal/database"
)

type Manager struct {
	dir            string
	db             *database.DB
	maxUsage       int // % - dispara limpeza
	targetLow      int // % - meta após limpeza
	segmentMinutes int // duração de cada segmento gravado, para estimar taxa de crescimento
}

func New(dir string, db *database.DB, maxUsage, targetLow, segmentMinutes int) *Manager {
	return &Manager{dir: dir, db: db, maxUsage: maxUsage, targetLow: targetLow, segmentMinutes: segmentMinutes}
}

type DiskUsage struct {
	TotalBytes uint64  `json:"total_bytes"`
	UsedBytes  uint64  `json:"used_bytes"`
	FreeBytes  uint64  `json:"free_bytes"`
	UsedPct    float64 `json:"used_pct"`
}

// DiskUsage retorna o uso atual do disco aponta erro para win, feito para linux
func (m *Manager) DiskUsage() (DiskUsage, error) {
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

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".mp4") {
			continue
		}
		filename := entry.Name()

		exists, err := m.db.ExistsByFilename(filename)
		if err != nil {
			log.Printf("[storage] erro ao checar existência de %s: %v", filename, err)
			continue
		}
		if exists {
			continue
		}

		info, err := entry.Info()
		if err != nil || info.Size() == 0 {
			continue
		}
		age := time.Since(info.ModTime())
		if age < segmentGuard {
			continue
		}

		fullPath := filepath.Join(m.dir, filename)
		duration, probeOK := probeDuration(fullPath)
		if !probeOK && age < staleBrokenWindow {
			// Segmento ainda aberto pelo FFmpeg (ex.: sem moov atom); aguarda finalizar.
			continue
		}
		createdAt := parseTimestampFromFilename(filename, info.ModTime())

		_, err = m.db.InsertVideo(&database.Video{
			Filename:  filename,
			Path:      fullPath,
			CreatedAt: createdAt,
			Duration:  duration,
			Size:      info.Size(),
			Status:    "complete",
		})
		if err != nil {
			log.Printf("[storage] erro ao indexar %s: %v", filename, err)
			continue
		}
		log.Printf("[storage] indexado: %s (%.1fMB, %ds)", filename, float64(info.Size())/1024/1024, duration)
	}

	m.reconcileMissingFiles()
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

// parseTimestampFromFilename tenta extrair a data/hora do nome no formato 2026-07-11_20-40-00.mp4; caso falhe, usa a data de modificação do arquivo.
func parseTimestampFromFilename(filename string, fallback time.Time) time.Time {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	t, err := time.ParseInLocation("2006-01-02_15-04-05", base, time.Local)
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

// RunCleanupLoop verifica periodicamente o uso de disco e aplica a política de retenção: quando ultrapassa maxUsage%, apaga os vídeos mais antigos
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
	if usage.UsedPct < float64(m.maxUsage) {
		return
	}

	log.Printf("[storage] uso de disco em %.1f%%, iniciando limpeza (meta: %d%%)", usage.UsedPct, m.targetLow)

	for usage.UsedPct > float64(m.targetLow) {
		oldest, err := m.db.OldestVideos(1)
		if err != nil || len(oldest) == 0 {
			log.Printf("[storage] nenhum vídeo restante para limpeza")
			break
		}
		v := oldest[0]
		if err := m.DeleteVideo(v.ID); err != nil {
			log.Printf("[storage] erro ao excluir %s: %v", v.Filename, err)
			break
		}
		log.Printf("[storage] excluído por política de retenção: %s", v.Filename)

		usage, err = m.DiskUsage()
		if err != nil {
			break
		}
	}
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

	if usage.UsedPct >= float64(m.maxUsage) {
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

	thresholdBytes := float64(usage.TotalBytes) * float64(m.maxUsage) / 100
	remainingBytes := thresholdBytes - float64(usage.UsedBytes)
	if remainingBytes <= 0 {
		return CleanupEstimate{Available: true, SecondsUntil: 0, Message: "limpeza deve ocorrer no próximo ciclo"}
	}

	secondsUntil := int64(remainingBytes / bytesPerSecond)
	return CleanupEstimate{Available: true, SecondsUntil: secondsUntil}
}
