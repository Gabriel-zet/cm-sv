package recorder

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

// ErrMJPEGClientLimitReached indica que o limite de clientes simultâneos do hub MJPEG foi atingido.
var ErrMJPEGClientLimitReached = errors.New("limite de transmissões ao vivo atingido")

/*
LiveMJPEG compartilha um único processo ffmpeg MJPEG entre múltiplos clientes HTTP
simultâneos (fan-out por frame JPEG), evitando múltiplas sessões RTSP na câmera e
reduzindo o uso de CPU no servidor.
*/
type LiveMJPEG struct {
	rtspURL    string
	maxClients int

	mu       sync.Mutex
	cmd      *exec.Cmd
	cancel   context.CancelFunc
	done     chan struct{}
	stopping chan struct{}
	running  bool
	nextID   uint64
	clients  map[uint64]chan []byte
}

func NewLiveMJPEG(rtspURL string, maxClients int) *LiveMJPEG {
	if maxClients <= 0 {
		maxClients = 2
	}
	return &LiveMJPEG{
		rtspURL:    rtspURL,
		maxClients: maxClients,
		clients:    make(map[uint64]chan []byte),
	}
}

// Subscribe registra um novo cliente no hub MJPEG, iniciando o ffmpeg compartilhado
// sob demanda quando o primeiro cliente conecta. O unsubscribe retornado é idempotente
// e encerra o ffmpeg automaticamente quando o último cliente desconecta.
func (m *LiveMJPEG) Subscribe() (<-chan []byte, func(), error) {
	for {
		m.mu.Lock()
		if m.stopping != nil {
			waitCh := m.stopping
			m.mu.Unlock()
			<-waitCh
			continue
		}

		if len(m.clients) >= m.maxClients {
			m.mu.Unlock()
			return nil, nil, ErrMJPEGClientLimitReached
		}

		if !m.running {
			if err := m.startLocked(); err != nil {
				m.mu.Unlock()
				return nil, nil, err
			}
		}

		m.nextID++
		id := m.nextID
		ch := make(chan []byte, 1)
		m.clients[id] = ch
		m.mu.Unlock()

		var once sync.Once
		unsubscribe := func() {
			once.Do(func() {
				m.unsubscribe(id)
			})
		}
		return ch, unsubscribe, nil
	}
}

func (m *LiveMJPEG) unsubscribe(id uint64) {
	m.mu.Lock()
	delete(m.clients, id)
	var cancel context.CancelFunc
	var done chan struct{}
	if len(m.clients) == 0 && m.running {
		if m.stopping == nil {
			m.stopping = m.done
		}
		cancel = m.cancel
		done = m.done
	}
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (m *LiveMJPEG) startLocked() error {
	ctx, cancel := context.WithCancel(context.Background())

	args := []string{
		"-rtsp_transport", "tcp",
		"-timeout", "10000000",
		"-analyzeduration", "1000000",
		"-probesize", "1000000",
		"-fflags", "+genpts",
		"-i", m.rtspURL,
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
		cancel()
		return fmt.Errorf("erro ao preparar stdout MJPEG: %w", err)
	}

	if err := cmd.Start(); err != nil {
		cancel()
		return fmt.Errorf("erro ao iniciar ffmpeg MJPEG: %w", err)
	}

	done := make(chan struct{})
	m.cmd = cmd
	m.cancel = cancel
	m.done = done
	m.stopping = nil
	m.running = true

	pid := cmd.Process.Pid
	log.Printf("[live-mjpeg] ffmpeg compartilhado iniciado (pid=%d)", pid)

	go m.readLoop(ctx, cancel, cmd, pid, stdout, done)
	return nil
}

func (m *LiveMJPEG) readLoop(ctx context.Context, cancel context.CancelFunc, cmd *exec.Cmd, pid int, stdout io.ReadCloser, done chan struct{}) {
	defer close(done)
	defer cancel()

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

	mr := multipart.NewReader(stdout, "ffmpeg")
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		payload, readErr := io.ReadAll(part)
		_ = part.Close()
		if readErr != nil || len(payload) == 0 {
			continue
		}

		header := fmt.Sprintf("--ffmpeg\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(payload))
		frame := make([]byte, 0, len(header)+len(payload)+2)
		frame = append(frame, header...)
		frame = append(frame, payload...)
		frame = append(frame, '\r', '\n')

		m.broadcast(frame)
	}

	cancel()
	_ = cmd.Wait()
	close(killTimerStop)

	m.mu.Lock()
	if m.cmd == cmd {
		m.running = false
		m.cmd = nil
		m.cancel = nil
		m.done = nil
		m.stopping = nil
		for id, ch := range m.clients {
			close(ch)
			delete(m.clients, id)
		}
	}
	m.mu.Unlock()
	log.Printf("[live-mjpeg] ffmpeg compartilhado encerrado (pid=%d)", pid)
}

func (m *LiveMJPEG) broadcast(frame []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ch := range m.clients {
		select {
		case ch <- frame:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- frame:
			default:
			}
		}
	}
}

func (m *LiveMJPEG) IsRunning() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running
}

func (m *LiveMJPEG) ClientCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.clients)
}

// Stop encerra o ffmpeg compartilhado MJPEG e aguarda seu término completo.
// É idempotente e seguro para chamadas concorrentes.
func (m *LiveMJPEG) Stop() {
	m.mu.Lock()
	var cancel context.CancelFunc
	var done chan struct{}
	if m.running {
		if m.stopping == nil {
			m.stopping = m.done
		}
		cancel = m.cancel
		done = m.done
	} else if m.stopping != nil {
		done = m.stopping
	}
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}
