package logrotate

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestWriterConcurrentWriteAndRotate(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "app.log")
	w, err := NewWriter(logPath, 512)
	if err != nil {
		t.Fatalf("NewWriter failed: %v", err)
	}

	var wg sync.WaitGroup
	const workers = 6
	const linesPerWorker = 40

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < linesPerWorker; j++ {
				w.WriteLine(fmt.Sprintf("worker=%d line=%d payload=abcdefghijklmnopqrstuvwxyz0123456789", id, j))
				if j%5 == 0 {
					w.Rotate()
				}
			}
		}(i)
	}

	wg.Wait()

	if err := w.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	if _, err := os.Stat(logPath); err != nil {
		t.Errorf("expected active log file %s to exist: %v", logPath, err)
	}
	if _, err := os.Stat(logPath + ".old"); err != nil {
		t.Errorf("expected rotated backup file %s.old to exist: %v", logPath, err)
	}
}
