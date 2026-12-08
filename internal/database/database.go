package database

import (
	"database/sql"
	"fmt"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const defaultCameraID = "camera-01"

type Video struct {
	ID        int64     `json:"id"`
	CameraID  string    `json:"camera_id"`
	Filename  string    `json:"filename"`
	Path      string    `json:"path"`
	CreatedAt time.Time `json:"created_at"`
	Duration  int       `json:"duration_seconds"`
	Size      int64     `json:"size_bytes"`
	Status    string    `json:"status"` // "recording", "complete", "deleted"
}

type CameraSettings struct {
	CameraID            string    `json:"camera_id"`
	Name                string    `json:"name"`
	Enabled             bool      `json:"enabled"`
	QuotaPct            float64   `json:"quota_pct"`
	SegmentMin          int       `json:"segment_minutes"`
	OfflineAfterSeconds int       `json:"offline_after_seconds"`
	UpdatedAt           time.Time `json:"updated_at"`
}

type StorageSettings struct {
	MaxUsage  int       `json:"max_usage"`
	TargetLow int       `json:"target_low"`
	UpdatedAt time.Time `json:"updated_at"`
}

type DB struct {
	conn *sql.DB
}

func Open(path string) (*DB, error) {
	conn, err := sql.Open("sqlite3", path+"?_journal_mode=WAL&_busy_timeout=5000")
	if err != nil {
		return nil, fmt.Errorf("erro ao abrir banco: %w", err)
	}
	conn.SetMaxOpenConns(1) // sqlite: evita "database is locked"

	baseSchema := `
	CREATE TABLE IF NOT EXISTS videos (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		camera_id TEXT NOT NULL DEFAULT 'camera-01',
		filename TEXT NOT NULL UNIQUE,
		path TEXT NOT NULL,
		created_at DATETIME NOT NULL,
		duration INTEGER DEFAULT 0,
		size INTEGER DEFAULT 0,
		status TEXT DEFAULT 'complete'
	);
	CREATE TABLE IF NOT EXISTS camera_settings (
		camera_id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		enabled INTEGER NOT NULL DEFAULT 1,
		quota_pct REAL NOT NULL DEFAULT 0,
		segment_minutes INTEGER NOT NULL DEFAULT 10,
		offline_after_seconds INTEGER NOT NULL DEFAULT 90,
		updated_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS storage_settings (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		max_usage INTEGER NOT NULL,
		target_low INTEGER NOT NULL,
		updated_at DATETIME NOT NULL
	);
	CREATE TABLE IF NOT EXISTS revoked_sessions (
		jti TEXT PRIMARY KEY,
		expires_at DATETIME NOT NULL
	);
	`
	if _, err := conn.Exec(baseSchema); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("erro ao criar schema: %w", err)
	}

	if err := ensureVideosCameraIDColumn(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}

	indexSchema := `
	CREATE INDEX IF NOT EXISTS idx_videos_created_at ON videos(created_at);
	CREATE INDEX IF NOT EXISTS idx_videos_status_created_at ON videos(status, created_at);
	CREATE INDEX IF NOT EXISTS idx_videos_camera_status_created_at ON videos(camera_id, status, created_at);
	CREATE INDEX IF NOT EXISTS idx_revoked_sessions_expires_at ON revoked_sessions(expires_at);
	`
	if _, err := conn.Exec(indexSchema); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("erro ao criar índices: %w", err)
	}

	return &DB{conn: conn}, nil
}

func ensureVideosCameraIDColumn(conn *sql.DB) error {
	rows, err := conn.Query(`PRAGMA table_info(videos)`)
	if err != nil {
		return fmt.Errorf("erro ao inspecionar tabela videos: %w", err)
	}
	hasCameraID := false
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			_ = rows.Close()
			return fmt.Errorf("erro ao ler colunas de videos: %w", err)
		}
		if name == "camera_id" {
			hasCameraID = true
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("erro ao iterar colunas de videos: %w", err)
	}
	_ = rows.Close()

	if !hasCameraID {
		if _, err := conn.Exec(`ALTER TABLE videos ADD COLUMN camera_id TEXT NOT NULL DEFAULT 'camera-01'`); err != nil {
			return fmt.Errorf("erro ao migrar tabela videos (camera_id): %w", err)
		}
	}
	return nil
}

func (d *DB) Close() error {
	return d.conn.Close()
}

func scanVideos(rows *sql.Rows) ([]Video, error) {
	var videos []Video
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.ID, &v.CameraID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status); err != nil {
			return nil, err
		}
		videos = append(videos, v)
	}
	return videos, rows.Err()
}

func (d *DB) InsertVideo(v *Video) (int64, error) {
	cameraID := v.CameraID
	if cameraID == "" {
		cameraID = defaultCameraID
	}
	res, err := d.conn.Exec(
		`INSERT INTO videos (camera_id, filename, path, created_at, duration, size, status) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		cameraID, v.Filename, v.Path, v.CreatedAt, v.Duration, v.Size, v.Status,
	)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (d *DB) UpdateVideoStats(filename string, duration int, size int64, status string) error {
	_, err := d.conn.Exec(
		`UPDATE videos SET duration = ?, size = ?, status = ? WHERE filename = ?`,
		duration, size, status, filename,
	)
	return err
}

func (d *DB) ExistsByFilename(filename string) (bool, error) {
	var count int
	err := d.conn.QueryRow(`SELECT COUNT(*) FROM videos WHERE filename = ?`, filename).Scan(&count)
	return count > 0, err
}

func (d *DB) ListVideos(limit, offset int) ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status != 'deleted'
		 ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanVideos(rows)
}

func (d *DB) ListVideosByCamera(cameraID string, limit, offset int) ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status != 'deleted' AND camera_id = ?
		 ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		cameraID, limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanVideos(rows)
}

/*
	ListVideosByDate retorna as gravações de um dia específico (formato "2006-01-02"), ordenadas da mais recente para a mais antiga.

Usa substr em vez de strftime: created_at é salvo como RFC3339 com o offset de fuso já embutido (ex: "2026-07-27T21:35:00-03:00"), e o strftime do
SQLite normaliza esse valor para UTC antes de extrair a data — o que desloca gravações feitas entre 21h e 23h59 (horário local) para o dia
seguinte. substr pega os 10 primeiros caracteres da string tal como gravada, sem essa reinterpretação de fuso.
*/
func (d *DB) ListVideosByDate(date string) ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status
		 FROM videos
		 WHERE status != 'deleted' AND substr(created_at, 1, 10) = ?
		 ORDER BY created_at DESC`,
		date,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanVideos(rows)
}

func (d *DB) ListVideosByCameraAndDate(cameraID, date string) ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status
		 FROM videos
		 WHERE status != 'deleted' AND camera_id = ? AND substr(created_at, 1, 10) = ?
		 ORDER BY created_at DESC`,
		cameraID, date,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanVideos(rows)
}

// RecordingDates retorna a lista de datas (formato "2006-01-02") que possuem pelo menos uma gravação, mais recentes primeiro. Usado para marcar no
// calendário do frontend quais dias têm vídeo disponível.
func (d *DB) RecordingDates() ([]string, error) {
	rows, err := d.conn.Query(
		`SELECT DISTINCT substr(created_at, 1, 10) as d
		 FROM videos WHERE status != 'deleted'
		 ORDER BY d DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var dates []string
	for rows.Next() {
		var date string
		if err := rows.Scan(&date); err != nil {
			return nil, err
		}
		dates = append(dates, date)
	}
	return dates, rows.Err()
}

func (d *DB) RecordingDatesByCamera(cameraID string) ([]string, error) {
	rows, err := d.conn.Query(
		`SELECT DISTINCT substr(created_at, 1, 10) as d
		 FROM videos WHERE status != 'deleted' AND camera_id = ?
		 ORDER BY d DESC`,
		cameraID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var dates []string
	for rows.Next() {
		var date string
		if err := rows.Scan(&date); err != nil {
			return nil, err
		}
		dates = append(dates, date)
	}
	return dates, rows.Err()
}

func (d *DB) GetVideo(id int64) (*Video, error) {
	var v Video
	err := d.conn.QueryRow(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status FROM videos WHERE id = ? AND status != 'deleted'`, id,
	).Scan(&v.ID, &v.CameraID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (d *DB) GetVideoByFilename(filename string) (*Video, error) {
	var v Video
	err := d.conn.QueryRow(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status FROM videos WHERE filename = ? AND status != 'deleted'`, filename,
	).Scan(&v.ID, &v.CameraID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// ListActiveVideos retorna todos os vídeos não deletados para reconciliação com o disco.
func (d *DB) ListActiveVideos() ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status FROM videos WHERE status != 'deleted'`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanVideos(rows)
}

func (d *DB) MarkDeleted(id int64) error {
	_, err := d.conn.Exec(`UPDATE videos SET status = 'deleted' WHERE id = ?`, id)
	return err
}

func (d *DB) DeletePermanently(id int64) error {
	_, err := d.conn.Exec(`DELETE FROM videos WHERE id = ?`, id)
	return err
}

// OldestVideos retorna os N vídeos mais antigos (não deletados), usado pela política de limpeza.
func (d *DB) OldestVideos(n int) ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status = 'complete'
		 ORDER BY created_at ASC LIMIT ?`, n,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanVideos(rows)
}

func (d *DB) OldestVideosByCamera(cameraID string, n int) ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status = 'complete' AND camera_id = ?
		 ORDER BY created_at ASC LIMIT ?`, cameraID, n,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanVideos(rows)
}

func (d *DB) LatestVideo() (*Video, error) {
	var v Video
	err := d.conn.QueryRow(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status = 'complete' ORDER BY created_at DESC LIMIT 1`,
	).Scan(&v.ID, &v.CameraID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &v, nil
}

func (d *DB) LatestVideoByCamera(cameraID string) (*Video, error) {
	var v Video
	err := d.conn.QueryRow(
		`SELECT id, camera_id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status = 'complete' AND camera_id = ? ORDER BY created_at DESC LIMIT 1`,
		cameraID,
	).Scan(&v.ID, &v.CameraID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &v, nil
}

func (d *DB) TotalBytesByCamera() (map[string]int64, error) {
	rows, err := d.conn.Query(
		`SELECT camera_id, COALESCE(SUM(size), 0)
		 FROM videos WHERE status != 'deleted'
		 GROUP BY camera_id`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	totals := make(map[string]int64)
	for rows.Next() {
		var camID string
		var sum int64
		if err := rows.Scan(&camID, &sum); err != nil {
			return nil, err
		}
		totals[camID] = sum
	}
	return totals, rows.Err()
}

func (d *DB) CountByStatus(status string) (int, error) {
	var count int
	err := d.conn.QueryRow(`SELECT COUNT(*) FROM videos WHERE status = ?`, status).Scan(&count)
	return count, err
}

// AverageRecentVideoSize retorna o tamanho médio (em bytes) dos últimos vídeos completos, usado para estimar a taxa de crescimento do disco.
func (d *DB) AverageRecentVideoSize(n int) (float64, error) {
	rows, err := d.conn.Query(
		`SELECT size FROM videos WHERE status = 'complete' ORDER BY created_at DESC LIMIT ?`, n,
	)
	if err != nil {
		return 0, err
	}
	defer rows.Close()

	var total int64
	var count int
	for rows.Next() {
		var size int64
		if err := rows.Scan(&size); err != nil {
			return 0, err
		}
		total += size
		count++
	}
	if count == 0 {
		return 0, rows.Err()
	}
	return float64(total) / float64(count), rows.Err()
}

// --- Configurações editáveis (persistidas em SQLite) ---

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (d *DB) SeedCameraSettings(s CameraSettings) error {
	updatedAt := s.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}
	_, err := d.conn.Exec(
		`INSERT OR IGNORE INTO camera_settings (camera_id, name, enabled, quota_pct, segment_minutes, offline_after_seconds, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		s.CameraID, s.Name, boolToInt(s.Enabled), s.QuotaPct, s.SegmentMin, s.OfflineAfterSeconds, updatedAt,
	)
	return err
}

func (d *DB) UpsertCameraSettings(s CameraSettings) error {
	updatedAt := s.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}
	_, err := d.conn.Exec(
		`INSERT INTO camera_settings (camera_id, name, enabled, quota_pct, segment_minutes, offline_after_seconds, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(camera_id) DO UPDATE SET
			name = excluded.name,
			enabled = excluded.enabled,
			quota_pct = excluded.quota_pct,
			segment_minutes = excluded.segment_minutes,
			offline_after_seconds = excluded.offline_after_seconds,
			updated_at = excluded.updated_at`,
		s.CameraID, s.Name, boolToInt(s.Enabled), s.QuotaPct, s.SegmentMin, s.OfflineAfterSeconds, updatedAt,
	)
	return err
}

func (d *DB) GetCameraSettings(cameraID string) (*CameraSettings, error) {
	var s CameraSettings
	var enabled int
	err := d.conn.QueryRow(
		`SELECT camera_id, name, enabled, quota_pct, segment_minutes, offline_after_seconds, updated_at
		 FROM camera_settings WHERE camera_id = ?`,
		cameraID,
	).Scan(&s.CameraID, &s.Name, &enabled, &s.QuotaPct, &s.SegmentMin, &s.OfflineAfterSeconds, &s.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	s.Enabled = enabled != 0
	return &s, nil
}

func (d *DB) ListCameraSettings() ([]CameraSettings, error) {
	rows, err := d.conn.Query(
		`SELECT camera_id, name, enabled, quota_pct, segment_minutes, offline_after_seconds, updated_at
		 FROM camera_settings ORDER BY camera_id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []CameraSettings
	for rows.Next() {
		var s CameraSettings
		var enabled int
		if err := rows.Scan(&s.CameraID, &s.Name, &enabled, &s.QuotaPct, &s.SegmentMin, &s.OfflineAfterSeconds, &s.UpdatedAt); err != nil {
			return nil, err
		}
		s.Enabled = enabled != 0
		list = append(list, s)
	}
	return list, rows.Err()
}

func (d *DB) SeedStorageSettings(s StorageSettings) error {
	updatedAt := s.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}
	_, err := d.conn.Exec(
		`INSERT OR IGNORE INTO storage_settings (id, max_usage, target_low, updated_at) VALUES (1, ?, ?, ?)`,
		s.MaxUsage, s.TargetLow, updatedAt,
	)
	return err
}

func (d *DB) UpsertStorageSettings(s StorageSettings) error {
	updatedAt := s.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now()
	}
	_, err := d.conn.Exec(
		`INSERT INTO storage_settings (id, max_usage, target_low, updated_at) VALUES (1, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
			max_usage = excluded.max_usage,
			target_low = excluded.target_low,
			updated_at = excluded.updated_at`,
		s.MaxUsage, s.TargetLow, updatedAt,
	)
	return err
}

func (d *DB) GetStorageSettings() (*StorageSettings, error) {
	var s StorageSettings
	err := d.conn.QueryRow(
		`SELECT max_usage, target_low, updated_at FROM storage_settings WHERE id = 1`,
	).Scan(&s.MaxUsage, &s.TargetLow, &s.UpdatedAt)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

// --- Sessões revogadas (persistência de logout entre reinícios) ---

func (d *DB) RevokeSession(jti string, expiresAt time.Time) error {
	if jti == "" {
		return nil
	}
	_, err := d.conn.Exec(
		`INSERT INTO revoked_sessions (jti, expires_at) VALUES (?, ?)
		 ON CONFLICT(jti) DO UPDATE SET expires_at = excluded.expires_at`,
		jti, expiresAt.UTC(),
	)
	return err
}

func (d *DB) IsSessionRevoked(jti string) (bool, error) {
	if jti == "" {
		return false, nil
	}
	var count int
	err := d.conn.QueryRow(
		`SELECT COUNT(*) FROM revoked_sessions WHERE jti = ? AND expires_at > ?`,
		jti, time.Now().UTC(),
	).Scan(&count)
	return count > 0, err
}

func (d *DB) PruneExpiredRevokedSessions() error {
	_, err := d.conn.Exec(`DELETE FROM revoked_sessions WHERE expires_at <= ?`, time.Now().UTC())
	return err
}
