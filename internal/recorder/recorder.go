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
	"syscall"
	"time"

	"camera-server/internal/logrotate"
)

type Status struct {
	Running      bool      `json:"running"`
	StartedAt    time.Time `json:"started_at"`
	RestartCount int       `json:"restart_count"`
	LastError    string    `json:"last_error,omitempty"`
}

const (
	defaultInitialBackoff = 2 * time.Second
	defaultMaxBackoff     = 60 * time.Second
	defaultStableDuration = 60 * time.Second
)

type Recorder struct {
	rtspURL        string
	outputDir      string
	segmentMin     int
	filenamePrefix string
	logPath        string
	initialBackoff time.Duration
	maxBackoff     time.Duration
	stableDuration time.Duration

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
		rtspURL:        rtspURL,
		outputDir:      outputDir,
		segmentMin:     segmentMin,
		logPath:        logPath,
		initialBackoff: defaultInitialBackoff,
		maxBackoff:     defaultMaxBackoff,
		stableDuration: defaultStableDuration,
	}
}

// Start inicia o loop de supervisão do ffmpeg em background.
// O loop reinicia o processo automaticamente caso ele termine.
func (r *Recorder) Start() {
	r.mu.Lock()
	if r.cancel != nil {
		r.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	r.ctx = ctx
	r.cancel = cancel
	r.done = done
	r.mu.Unlock()

	go r.superviseLoop(ctx, done)
}

// Stop encerra o loop de supervisão e aguarda o encerramento completo do ffmpeg.
// É idempotente e seguro para chamadas concorrentes ou antes de Start.
func (r *Recorder) Stop() {
	r.mu.Lock()
	cancel := r.cancel
	done := r.done
	r.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (r *Recorder) superviseLoop(ctx context.Context, done chan struct{}) {
	defer func() {
		r.mu.Lock()
		r.running = false
		r.cmd = nil
		if r.done == done {
			r.cancel = nil
			r.done = nil
			r.ctx = nil
		}
		r.mu.Unlock()
		close(done)
	}()

	initialBackoff := r.initialBackoff
	if initialBackoff <= 0 {
		initialBackoff = defaultInitialBackoff
	}
	maxBackoff := r.maxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultMaxBackoff
	}
	stableDuration := r.stableDuration
	if stableDuration <= 0 {
		stableDuration = defaultStableDuration
	}

	backoff := initialBackoff

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		runStart := time.Now()
		err := r.runFFmpeg(ctx)
		runDuration := time.Since(runStart)

		if ctx.Err() != nil {
			r.mu.Lock()
			r.running = false
			r.cmd = nil
			r.mu.Unlock()
			return
		}

		if runDuration >= stableDuration {
			backoff = initialBackoff
		}

		if err != nil {
			safeErr := redactRTSP(err.Error(), r.rtspURL)
			r.mu.Lock()
			r.lastError = safeErr
			r.running = false
			r.cmd = nil
			r.restartCount++
			restarts := r.restartCount
			r.mu.Unlock()
			log.Printf("[recorder] ffmpeg encerrou com erro: %s (tentativa %d)", safeErr, restarts)
		} else {
			r.mu.Lock()
			r.running = false
			r.cmd = nil
			r.restartCount++
			restarts := r.restartCount
			r.mu.Unlock()
			log.Printf("[recorder] ffmpeg encerrou (tentativa %d)", restarts)
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}

		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (r *Recorder) SetFilenamePrefix(prefix string) {
	r.mu.Lock()
	r.filenamePrefix = prefix
	r.mu.Unlock()
}

func (r *Recorder) SegmentMin() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.segmentMin
}

func (r *Recorder) SetSegmentMin(min int) {
	if min <= 0 {
		return
	}
	r.mu.Lock()
	r.segmentMin = min
	r.mu.Unlock()
}

// runFFmpeg executa o ffmpeg uma vez e bloqueia até ele terminar.
func (r *Recorder) runFFmpeg(ctx context.Context) error {
	if err := os.MkdirAll(r.outputDir, 0755); err != nil {
		return fmt.Errorf("erro ao criar diretório de saída: %w", err)
	}

	r.mu.Lock()
	prefix := r.filenamePrefix
	segMin := r.segmentMin
	r.mu.Unlock()
	if segMin <= 0 {
		segMin = 10
	}

	pattern := filepath.Join(r.outputDir, prefix+"%Y-%m-%d_%H-%M-%S.mp4")
	segmentSeconds := segMin * 60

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

	pid := cmd.Process.Pid
	r.mu.Lock()
	r.cmd = cmd
	r.running = true
	r.startedAt = time.Now()
	r.lastError = ""
	r.mu.Unlock()

	log.Printf("[recorder] ffmpeg iniciado (pid=%d)", pid)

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

	// copia stderr do ffmpeg para o arquivo de log antes de cmd.Wait(),
	// redigindo URLs RTSP e garantindo que o log só feche após o fim da leitura.
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	lineCount := 0
	for scanner.Scan() {
		logWriter.WriteLine(redactRTSP(scanner.Text(), r.rtspURL))
		lineCount++
		if lineCount%500 == 0 {
			logWriter.Rotate()
		}
	}

	err = cmd.Wait()
	close(killTimerStop)

	if ctx.Err() != nil {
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
