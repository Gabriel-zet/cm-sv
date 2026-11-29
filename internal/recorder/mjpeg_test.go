package recorder

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLiveMJPEGSharesSingleFFmpegAndStopsWhenEmpty(t *testing.T) {
	tmpDir := t.TempDir()
	pidFile := filepath.Join(tmpDir, "mjpeg.pids")
	cleanupPIDFile(t, pidFile)

	script := fmt.Sprintf(`#!/bin/sh
echo $$ >> %q
while true; do
  printf -- "--ffmpeg\r\nContent-Type: image/jpeg\r\n\r\nFAKEJPEG\r\n"
  sleep 0.03
done
`, pidFile)
	setupFakeFFmpeg(t, script)

	hub := NewLiveMJPEG(testRTSPURL, 2)
	t.Cleanup(hub.Stop)

	ch1, unsub1, err := hub.Subscribe()
	if err != nil {
		t.Fatalf("client 1 Subscribe() failed: %v", err)
	}
	defer unsub1()

	ch2, unsub2, err := hub.Subscribe()
	if err != nil {
		t.Fatalf("client 2 Subscribe() failed: %v", err)
	}
	defer unsub2()

	if _, _, err := hub.Subscribe(); !errors.Is(err, ErrMJPEGClientLimitReached) {
		t.Fatalf("client 3 expected ErrMJPEGClientLimitReached, got %v", err)
	}

	// Both clients must receive frames from the same shared ffmpeg process.
	for i, ch := range []<-chan []byte{ch1, ch2} {
		select {
		case frame, ok := <-ch:
			if !ok || !strings.Contains(string(frame), "FAKEJPEG") {
				t.Fatalf("client %d expected FAKEJPEG frame, got ok=%v frame=%q", i+1, ok, string(frame))
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("client %d timed out waiting for frame", i+1)
		}
	}

	pid := waitForPIDFile(t, pidFile, 2*time.Second)
	if hub.ClientCount() != 2 {
		t.Fatalf("expected ClientCount=2, got %d", hub.ClientCount())
	}

	// Disconnecting client 1 must keep ffmpeg running for client 2.
	unsub1()
	if !hub.IsRunning() || hub.ClientCount() != 1 {
		t.Fatalf("expected hub running with 1 client after unsub1, running=%v count=%d", hub.IsRunning(), hub.ClientCount())
	}

	// Disconnecting last client must terminate and reap ffmpeg.
	unsub2()
	if hub.IsRunning() || hub.ClientCount() != 0 {
		t.Fatalf("expected hub stopped after last client left, running=%v count=%d", hub.IsRunning(), hub.ClientCount())
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatalf("expected shared ffmpeg (pid=%d) to be terminated after last client disconnected", pid)
	}

	// Idempotent Stop() on already-stopped hub.
	hub.Stop()
}
