package recorder

import (
	"bufio"
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"camera-server/internal/logrotate"
)

type Status struct {
	Running      bool      `json:"running"`
	StartedAt    time.Time `json:"started_at"`
	RestartCount int       `json:"restart_count"`
	LastError    string    `json:"last_error,omitempty"`
}

type Recorder struct {
	rtspURL      string
	outputDir    string
	segmentMin   int
	logPath      string

	mu           sync.Mutex
	cmd          *exec.Cmd
	running      bool
	startedAt    time.Time
	restartCount int
	lastError    string

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
}

func New(rtspURL, outputDir string, segmentMin int, logPath string) *Recorder {
	return &Recorder{
		rtspURL:    rtspURL,
		outputDir:  outputDir,
		segmentMin: segmentMin,
		logPath:    logPath,
	}
}

// Start inicia o loop de supervisão do ffmpeg em background.
// O loop reinicia o processo automaticamente caso ele termine.
func (r *Recorder) Start() {
	r.ctx, r.cancel = context.WithCancel(context.Background())
	r.done = make(chan struct{})
	go r.superviseLoop()
}

func (r *Recorder) Stop() {
	if r.cancel != nil {
		r.cancel()
	}
	if r.done != nil {
		<-r.done
	}
}

func (r *Recorder) superviseLoop() {
	defer close(r.done)

	backoff := 2 * time.Second
	const maxBackoff = 60 * time.Second

	for {
		select {
		case <-r.ctx.Done():
			return
		default:
		}

		err := r.runFFmpeg()
		if err != nil {
			r.mu.Lock()
			r.lastError = err.Error()
			r.running = false
			r.restartCount++
			r.mu.Unlock()
			log.Printf("[recorder] ffmpeg encerrou com erro: %v (tentativa %d)", err, r.restartCount)
		} else {
			r.mu.Lock()
			r.running = false
			r.restartCount++
			r.mu.Unlock()
			log.Printf("[recorder] ffmpeg encerrou (tentativa %d)", r.restartCount)
		}

		select {
		case <-r.ctx.Done():
			return
		case <-time.After(backoff):
		}

		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

// runFFmpeg executa o ffmpeg uma vez e bloqueia até ele terminar.
func (r *Recorder) runFFmpeg() error {
	if err := os.MkdirAll(r.outputDir, 0755); err != nil {
		return fmt.Errorf("erro ao criar diretório de saída: %w", err)
	}

	pattern := filepath.Join(r.outputDir, "%Y-%m-%d_%H-%M-%S.mp4")
	segmentSeconds := r.segmentMin * 60

	args := []string{
		"-rtsp_transport", "tcp",
		"-timeout", "10000000", // 10s em microsegundos para conexão
		"-fflags", "+genpts",
		"-i", r.rtspURL,
		"-c:v", "copy", // sem reencodar vídeo
		"-c:a", "aac", // converte áudio PCM A-law para AAC (compatibilidade MP4)
		"-b:a", "32k", // 8kHz mono não sustenta bitrate maior (ffmpeg clampava sozinho antes)
		"-avoid_negative_ts", "make_zero",
		"-f", "segment",
		"-segment_time", fmt.Sprintf("%d", segmentSeconds),
		"-segment_format", "mp4",
		"-segment_atclocktime", "1",
		"-reset_timestamps", "1",
		"-strftime", "1",
		pattern,
	}

	cmd := exec.CommandContext(r.ctx, "ffmpeg", args...)

	logWriter, err := logrotate.NewWriter(r.logPath, logrotate.DefaultMaxBytes)
	if err != nil {
		return fmt.Errorf("erro ao abrir log: %w", err)
	}
	defer logWriter.Close()

	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("erro ao iniciar ffmpeg: %w", err)
	}

	r.mu.Lock()
	r.cmd = cmd
	r.running = true
	r.startedAt = time.Now()
	r.lastError = ""
	r.mu.Unlock()

	log.Printf("[recorder] ffmpeg iniciado (pid=%d)", cmd.Process.Pid)

	// copia stderr do ffmpeg para o arquivo de log, rotacionando por tamanho
	// periodicamente (sessões de ffmpeg podem durar horas sem reiniciar)
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	go func() {
		lineCount := 0
		for scanner.Scan() {
			logWriter.WriteLine(scanner.Text())
			lineCount++
			if lineCount%500 == 0 {
				logWriter.Rotate()
			}
		}
	}()

	err = cmd.Wait()
	if r.ctx.Err() != nil {
		// encerrado intencionalmente (Stop chamado)
		return nil
	}
	return err
}

func (r *Recorder) GetStatus() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Status{
		Running:      r.running,
		StartedAt:    r.startedAt,
		RestartCount: r.restartCount,
		LastError:    r.lastError,
	}
}
