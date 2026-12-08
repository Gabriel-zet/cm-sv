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

/*
LiveHLS converte o stream RTSP para HLS (m3u8) sob demanda, para visualização ao vivo no navegador. O processo ffmpeg só roda enquanto houver visualizadores ativos, para poupar CPU no notebook.
*/
type LiveHLS struct {
	rtspURL string
	hlsDir  string
	logPath string

	mu         sync.Mutex
	cmd        *exec.Cmd
	cancel     context.CancelFunc
	done       chan struct{}
	lastAccess time.Time
	running    bool
}

func NewLiveHLS(rtspURL, hlsDir, logPath string) *LiveHLS {
	return &LiveHLS{rtspURL: rtspURL, hlsDir: hlsDir, logPath: logPath}
}

/*
Touch marca que houve acesso recente (chamado a cada request ao m3u8/segmentos)
e garante que o ffmpeg de live view esteja rodando.
*/
func (l *LiveHLS) Touch() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastAccess = time.Now()
	if l.running {
		return nil
	}
	return l.startLocked()
}

func (l *LiveHLS) startLocked() error {
	if err := os.MkdirAll(l.hlsDir, 0755); err != nil {
		return fmt.Errorf("erro ao criar diretório HLS: %w", err)
	}
	// limpa segmentos antigos de uma sessão anterior
	entries, _ := os.ReadDir(l.hlsDir)
	for _, e := range entries {
		os.Remove(filepath.Join(l.hlsDir, e.Name()))
	}

	ctx, cancel := context.WithCancel(context.Background())
	playlist := filepath.Join(l.hlsDir, "live.m3u8")

	args := []string{
		"-rtsp_transport", "tcp",
		"-timeout", "10000000",
		"-analyzeduration", "1000000",
		"-probesize", "1000000",
		"-fflags", "+genpts",
		"-i", l.rtspURL,
		/* HEVC não é decodificado pela maioria dos navegadores (Chrome/Brave/Edge);
		reencoda para H.264 só na visualização ao vivo. A gravação em disco
		continua em HEVC via stream copy, sem esse custo extra de CPU. */
		"-c:v", "libx264",
		"-preset", "ultrafast",
		"-tune", "zerolatency",
		"-pix_fmt", "yuv420p",
		"-crf", "28",
		"-vf", "scale=-2:480", // reduz resolução só no live view, para poupar CPU no notebook
		"-g", "24",
		"-c:a", "aac",
		"-ar", "44100",
		"-ac", "1",
		"-b:a", "64k",
		"-f", "hls",
		"-hls_time", "2",
		"-hls_list_size", "6",
		"-hls_flags", "delete_segments+omit_endlist+independent_segments+temp_file",
		"-hls_segment_type", "fmp4",
		"-hls_fmp4_init_filename", "init.mp4",
		"-hls_segment_filename", filepath.Join(l.hlsDir, "seg_%03d.m4s"),
		playlist,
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

	logWriter, err := logrotate.NewWriter(l.logPath, logrotate.DefaultMaxBytes)
	if err != nil {
		cancel()
		return fmt.Errorf("erro ao abrir log do live: %w", err)
	}

	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		logWriter.Close()
		return fmt.Errorf("erro ao preparar stderr do live: %w", err)
	}

	if err := cmd.Start(); err != nil {
		cancel()
		logWriter.Close()
		return fmt.Errorf("erro ao iniciar ffmpeg (live): %w", err)
	}

	done := make(chan struct{})
	l.cmd = cmd
	l.cancel = cancel
	l.done = done
	l.running = true

	pid := cmd.Process.Pid
	log.Printf("[live] ffmpeg HLS iniciado (pid=%d)", pid)

	go func() {
		defer close(done)
		defer logWriter.Close()
		defer cancel()

		// Garante encerramento forçado do grupo de processos se ignorar SIGTERM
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

		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 64*1024), 1024*1024)
		lineCount := 0
		for scanner.Scan() {
			logWriter.WriteLine(redactRTSP(scanner.Text(), l.rtspURL))
			lineCount++
			if lineCount%500 == 0 {
				logWriter.Rotate()
			}
		}

		_ = cmd.Wait()
		close(killTimerStop)

		l.mu.Lock()
		if l.cmd == cmd {
			l.running = false
			l.cmd = nil
			l.cancel = nil
			l.done = nil
		}
		l.mu.Unlock()
		log.Printf("[live] ffmpeg HLS encerrado")
	}()

	// watchdog: encerra o ffmpeg se ninguém acessar o stream por 30s
	go l.idleWatchdog(ctx, cancel)

	return nil
}

func (l *LiveHLS) idleWatchdog(ctx context.Context, cancel context.CancelFunc) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			l.mu.Lock()
			idle := time.Since(l.lastAccess)
			l.mu.Unlock()
			if idle > 30*time.Second {
				log.Printf("[live] sem visualizadores há %v, encerrando HLS", idle)
				cancel()
				return
			}
		}
	}
}

func (l *LiveHLS) Dir() string {
	return l.hlsDir
}

func (l *LiveHLS) IsRunning() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.running
}

// Stop encerra o ffmpeg do live view, se estiver rodando, e aguarda seu término completo.
// É idempotente e seguro para chamadas concorrentes.
func (l *LiveHLS) Stop() {
	l.mu.Lock()
	cancel := l.cancel
	done := l.done
	l.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}
