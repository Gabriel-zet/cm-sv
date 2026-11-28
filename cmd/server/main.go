package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"camera-server/internal/api"
	"camera-server/internal/auth"
	"camera-server/internal/config"
	"camera-server/internal/database"
	"camera-server/internal/recorder"
	"camera-server/internal/storage"
)

func main() {
	configPath := flag.String("config", "configs/config.json", "caminho para o arquivo de configuração")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("erro ao carregar configuração: %v", err)
	}

	if cfg.Camera.RTSP == "" {
		log.Fatal("camera.rtsp não configurado em config.json")
	}
	if cfg.Auth.Username == "" || cfg.Auth.PasswordHash == "" {
		log.Fatal("auth.username e auth.password_hash precisam estar configurados (use a ferramenta de geração de hash)")
	}

	recordingsDir := filepath.Join(cfg.Storage.Path, "recordings")
	hlsDir := filepath.Join(cfg.Storage.Path, "hls")
	logsDir := filepath.Join(cfg.Storage.Path, "logs")
	for _, dir := range []string{recordingsDir, hlsDir, logsDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			log.Fatalf("erro ao criar diretório %s: %v", dir, err)
		}
	}

	dbPath := filepath.Join(cfg.Storage.Path, "camera.db")
	db, err := database.Open(dbPath)
	if err != nil {
		log.Fatalf("erro ao abrir banco de dados: %v", err)
	}
	defer db.Close()

	st := storage.New(recordingsDir, db, cfg.Storage.MaxUsage, cfg.Storage.TargetLow, cfg.Storage.SegmentMin)

	ffmpegLogPath := filepath.Join(logsDir, "ffmpeg.log")
	rec := recorder.New(cfg.Camera.RTSP, recordingsDir, cfg.Storage.SegmentMin, ffmpegLogPath)
	rec.Start()
	defer rec.Stop()

	liveLogPath := filepath.Join(logsDir, "ffmpeg-live.log")
	live := recorder.NewLiveHLS(cfg.Camera.RTSP, hlsDir, liveLogPath)

	authMgr := auth.NewManager(cfg.Auth.Username, cfg.Auth.PasswordHash)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go st.RunIndexer(ctx, 30*time.Second)
	go st.RunCleanupLoop(ctx, 2*time.Minute)

	frontendDir := "web/frontend/dist"
	srv := api.NewServer(cfg, db, st, rec, live, authMgr, frontendDir)

	httpServer := &http.Server{
		Addr:    fmt.Sprintf(":%d", cfg.Server.Port),
		Handler: srv.Routes(),
	}

	go func() {
		log.Printf("servidor escutando na porta %d", cfg.Server.Port)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("erro no servidor HTTP: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh

	log.Println("encerrando servidor...")
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	httpServer.Shutdown(shutdownCtx)
	cancel()
	rec.Stop()
	live.Stop()
	live.Stop()
	log.Println("encerrado com sucesso")
}
