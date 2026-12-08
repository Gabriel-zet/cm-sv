package recorder

import (
	"bytes"
	"errors"
	"testing"
)

func TestPushLiveHubPublishSubscribeAndLimits(t *testing.T) {
	hub := NewPushLiveHub(2)
	if hub.IsLive() {
		t.Fatalf("expected fresh PushLiveHub not to be live")
	}

	if _, _, err := hub.Subscribe(); !errors.Is(err, ErrPushLiveUnavailable) {
		t.Fatalf("expected ErrPushLiveUnavailable before any frame, got %v", err)
	}

	if err := hub.PublishFrame([]byte("not-jpeg")); !errors.Is(err, ErrInvalidJPEGFrame) {
		t.Fatalf("expected ErrInvalidJPEGFrame for non-JPEG bytes, got %v", err)
	}

	oversized := make([]byte, MaxPushFrameBytes+1)
	oversized[0] = 0xFF
	oversized[1] = 0xD8
	if err := hub.PublishFrame(oversized); !errors.Is(err, ErrPushFrameTooLarge) {
		t.Fatalf("expected ErrPushFrameTooLarge for oversized frame, got %v", err)
	}

	validJPEG := []byte{0xFF, 0xD8, 'J', 'P', 'E', 'G', 0xFF, 0xD9}
	if err := hub.PublishFrame(validJPEG); err != nil {
		t.Fatalf("PublishFrame failed: %v", err)
	}
	if !hub.IsLive() {
		t.Fatalf("expected hub to be live after PublishFrame")
	}

	ch1, unsub1, err := hub.Subscribe()
	if err != nil {
		t.Fatalf("Subscribe 1 failed: %v", err)
	}
	defer unsub1()

	frame1 := <-ch1
	if !bytes.Contains(frame1, []byte("--ffmpeg\r\nContent-Type: image/jpeg")) || !bytes.Contains(frame1, validJPEG) {
		t.Fatalf("unexpected formatted multipart frame: %q", string(frame1))
	}

	ch2, unsub2, err := hub.Subscribe()
	if err != nil {
		t.Fatalf("Subscribe 2 failed: %v", err)
	}
	defer unsub2()
	<-ch2

	if _, _, err := hub.Subscribe(); !errors.Is(err, ErrMJPEGClientLimitReached) {
		t.Fatalf("expected ErrMJPEGClientLimitReached for 3rd client, got %v", err)
	}

	doneStream, err := hub.BeginStream()
	if err != nil {
		t.Fatalf("BeginStream failed: %v", err)
	}
	if _, err := hub.BeginStream(); !errors.Is(err, ErrPushStreamAlreadyActive) {
		t.Fatalf("expected ErrPushStreamAlreadyActive for concurrent stream, got %v", err)
	}
	doneStream()

	doneStream2, err := hub.BeginStream()
	if err != nil {
		t.Fatalf("BeginStream after release failed: %v", err)
	}
	doneStream2()

	hub.Stop()
	hub.Stop()
	if _, ok := <-ch1; ok {
		t.Fatalf("expected subscriber channel ch1 to close on Stop()")
	}
}
