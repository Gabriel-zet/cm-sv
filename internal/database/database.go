package database

import (
	"database/sql"
	"fmt"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

type Video struct {
	ID        int64     `json:"id"`
	Filename  string    `json:"filename"`
	Path      string    `json:"path"`
	CreatedAt time.Time `json:"created_at"`
	Duration  int       `json:"duration_seconds"`
	Size      int64     `json:"size_bytes"`
	Status    string    `json:"status"` // "recording", "complete", "deleted"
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

	schema := `
	CREATE TABLE IF NOT EXISTS videos (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		filename TEXT NOT NULL UNIQUE,
		path TEXT NOT NULL,
		created_at DATETIME NOT NULL,
		duration INTEGER DEFAULT 0,
		size INTEGER DEFAULT 0,
		status TEXT DEFAULT 'complete'
	);
	CREATE INDEX IF NOT EXISTS idx_videos_created_at ON videos(created_at);
	CREATE INDEX IF NOT EXISTS idx_videos_status_created_at ON videos(status, created_at);
	`
	if _, err := conn.Exec(schema); err != nil {
		return nil, fmt.Errorf("erro ao criar schema: %w", err)
	}

	return &DB{conn: conn}, nil
}

func (d *DB) Close() error {
	return d.conn.Close()
}

func (d *DB) InsertVideo(v *Video) (int64, error) {
	res, err := d.conn.Exec(
		`INSERT INTO videos (filename, path, created_at, duration, size, status) VALUES (?, ?, ?, ?, ?, ?)`,
		v.Filename, v.Path, v.CreatedAt, v.Duration, v.Size, v.Status,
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
		`SELECT id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status != 'deleted'
		 ORDER BY created_at DESC LIMIT ? OFFSET ?`,
		limit, offset,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var videos []Video
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.ID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status); err != nil {
			return nil, err
		}
		videos = append(videos, v)
	}
	return videos, rows.Err()
}

/*
	ListVideosByDate retorna as gravações de um dia específico (formato "2006-01-02"), ordenadas da mais recente para a mais antiga.

Usa substr em vez de strftime: created_at é salvo como RFC3339 com o offset de fuso já embutido (ex: "2026-07-27T21:35:00-03:00"), e o strftime do
SQLite normaliza esse valor para UTC antes de extrair a data — o que desloca gravações feitas entre 21h e 23h59 (horário local) para o dia
seguinte. substr pega os 10 primeiros caracteres da string tal como gravada, sem essa reinterpretação de fuso.
*/
func (d *DB) ListVideosByDate(date string) ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, filename, path, created_at, duration, size, status
		 FROM videos
		 WHERE status != 'deleted' AND substr(created_at, 1, 10) = ?
		 ORDER BY created_at DESC`,
		date,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var videos []Video
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.ID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status); err != nil {
			return nil, err
		}
		videos = append(videos, v)
	}
	return videos, rows.Err()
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
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		dates = append(dates, d)
	}
	return dates, rows.Err()
}

func (d *DB) GetVideo(id int64) (*Video, error) {
	var v Video
	err := d.conn.QueryRow(
		`SELECT id, filename, path, created_at, duration, size, status FROM videos WHERE id = ? AND status != 'deleted'`, id,
	).Scan(&v.ID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

func (d *DB) GetVideoByFilename(filename string) (*Video, error) {
	var v Video
	err := d.conn.QueryRow(
		`SELECT id, filename, path, created_at, duration, size, status FROM videos WHERE filename = ? AND status != 'deleted'`, filename,
	).Scan(&v.ID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// ListActiveVideos retorna todos os vídeos não deletados para reconciliação com o disco.
func (d *DB) ListActiveVideos() ([]Video, error) {
	rows, err := d.conn.Query(
		`SELECT id, filename, path, created_at, duration, size, status FROM videos WHERE status != 'deleted'`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var videos []Video
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.ID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status); err != nil {
			return nil, err
		}
		videos = append(videos, v)
	}
	return videos, rows.Err()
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
		`SELECT id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status = 'complete'
		 ORDER BY created_at ASC LIMIT ?`, n,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var videos []Video
	for rows.Next() {
		var v Video
		if err := rows.Scan(&v.ID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status); err != nil {
			return nil, err
		}
		videos = append(videos, v)
	}
	return videos, rows.Err()
}

func (d *DB) LatestVideo() (*Video, error) {
	var v Video
	err := d.conn.QueryRow(
		`SELECT id, filename, path, created_at, duration, size, status
		 FROM videos WHERE status = 'complete' ORDER BY created_at DESC LIMIT 1`,
	).Scan(&v.ID, &v.Filename, &v.Path, &v.CreatedAt, &v.Duration, &v.Size, &v.Status)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &v, nil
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
