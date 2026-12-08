package recorder

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	MaxPushFrameBytes   = 4 * 1024 * 1024 // 4 MiB por frame JPEG
	defaultPushFrameTTL = 15 * time.Second
)

var (
	ErrPushLiveUnavailable     = errors.New("stream push ao vivo indisponível")
	ErrPushStreamAlreadyActive = errors.New("já existe um transmissor ativo para esta câmera")
	ErrInvalidJPEGFrame        = errors.New("frame JPEG inválido")
	ErrPushFrameTooLarge       = errors.New("frame excede o tamanho máximo permitido")
)

// PushLiveHub distribui frames JPEG enviados via HTTP push (push_ingest) para clientes MJPEG.
type PushLiveHub struct {
	maxClients int
	frameTTL   time.Duration

	mu          sync.Mutex
	streaming   bool
	streamSeq   uint64
	lastFrame   []byte
	lastFrameAt time.Time
	nextID      uint64
	clients     map[uint64]chan []byte
}

func NewPushLiveHub(maxClients int) *PushLiveHub {
	if maxClients <= 0 {
		maxClients = 2
	}
	return &PushLiveHub{
		maxClients: maxClients,
		frameTTL:   defaultPushFrameTTL,
		clients:    make(map[uint64]chan []byte),
	}
}

func (h *PushLiveHub) isLiveLocked(now time.Time) bool {
	if h.streaming {
		return true
	}
	return !h.lastFrameAt.IsZero() && now.Sub(h.lastFrameAt) <= h.frameTTL
}

func (h *PushLiveHub) IsLive() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.isLiveLocked(time.Now())
}

func (h *PushLiveHub) ClientCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

// BeginStream reserva o slot único de publicação contínua (multipart push) para a câmera.
func (h *PushLiveHub) BeginStream() (func(), error) {
	h.mu.Lock()
	if h.streaming {
		h.mu.Unlock()
		return nil, ErrPushStreamAlreadyActive
	}
	h.streaming = true
	h.streamSeq++
	seq := h.streamSeq
	h.mu.Unlock()

	var once sync.Once
	done := func() {
		once.Do(func() {
			h.mu.Lock()
			if h.streamSeq == seq {
				h.streaming = false
			}
			h.mu.Unlock()
		})
	}
	return done, nil
}

// PublishFrame valida um frame JPEG, formata como parte multipart MJPEG e distribui aos clientes conectados.
func (h *PushLiveHub) PublishFrame(jpegBytes []byte) error {
	if len(jpegBytes) > MaxPushFrameBytes {
		return ErrPushFrameTooLarge
	}
	if len(jpegBytes) < 4 || jpegBytes[0] != 0xFF || jpegBytes[1] != 0xD8 {
		return ErrInvalidJPEGFrame
	}

	header := fmt.Sprintf("--ffmpeg\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n", len(jpegBytes))
	frame := make([]byte, 0, len(header)+len(jpegBytes)+2)
	frame = append(frame, header...)
	frame = append(frame, jpegBytes...)
	frame = append(frame, '\r', '\n')

	now := time.Now()
	h.mu.Lock()
	h.lastFrame = frame
	h.lastFrameAt = now
	for _, ch := range h.clients {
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
	h.mu.Unlock()
	return nil
}

// Subscribe registra um cliente leitor de MJPEG; retorna ErrPushLiveUnavailable se não houver feed ativo.
func (h *PushLiveHub) Subscribe() (<-chan []byte, func(), error) {
	now := time.Now()
	h.mu.Lock()
	if !h.isLiveLocked(now) {
		h.mu.Unlock()
		return nil, nil, ErrPushLiveUnavailable
	}
	if len(h.clients) >= h.maxClients {
		h.mu.Unlock()
		return nil, nil, ErrMJPEGClientLimitReached
	}

	h.nextID++
	id := h.nextID
	ch := make(chan []byte, 1)
	h.clients[id] = ch
	if len(h.lastFrame) > 0 && now.Sub(h.lastFrameAt) <= h.frameTTL {
		ch <- h.lastFrame
	}
	h.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			h.mu.Lock()
			if cur, ok := h.clients[id]; ok {
				close(cur)
				delete(h.clients, id)
			}
			h.mu.Unlock()
		})
	}
	return ch, unsubscribe, nil
}

// Stop encerra o hub push e desconecta todos os visualizadores ativos. Idempotente.
func (h *PushLiveHub) Stop() {
	h.mu.Lock()
	h.streaming = false
	h.streamSeq++
	h.lastFrame = nil
	h.lastFrameAt = time.Time{}
	for id, ch := range h.clients {
		close(ch)
		delete(h.clients, id)
	}
	h.mu.Unlock()
}
