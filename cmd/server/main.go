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
	"strings"
	"syscall"
	"time"

	"camera-server/internal/api"
	"camera-server/internal/auth"
	"camera-server/internal/camera"
	"camera-server/internal/config"
	"camera-server/internal/database"
	"camera-server/internal/storage"
)

func main() {
	configPath := flag.String("config", "configs/config.json", "caminho para o arquivo de configuração")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatalf("erro ao carregar configuração: %v", err)
	}

	if len(cfg.Cameras) == 0 {
		log.Fatal("nenhuma câmera configurada em config.json")
	}
	for _, cam := range cfg.Cameras {
		if cam.Mode == config.CameraModeRTSPPull && cam.IsEnabled() && cam.RTSP == "" {
			log.Fatalf("câmera %s (rtsp_pull) habilitada sem URL rtsp em config.json", cam.ID)
		}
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

	if err := db.SeedStorageSettings(database.StorageSettings{
		MaxUsage:  cfg.Storage.MaxUsage,
		TargetLow: cfg.Storage.TargetLow,
	}); err != nil {
		log.Fatalf("erro ao inicializar configurações de armazenamento: %v", err)
	}

	st := storage.New(recordingsDir, db, cfg.Storage.MaxUsage, cfg.Storage.TargetLow, cfg.Storage.SegmentMin)
	if defCam, ok := cfg.DefaultCamera(); ok {
		st.SetDefaultCameraID(defCam.ID)
	}

	camMgr, err := camera.NewManager(cfg, db, recordingsDir, hlsDir, logsDir)
	if err != nil {
		log.Fatalf("erro ao inicializar gerenciador de câmeras: %v", err)
	}
	camMgr.StartAll()
	defer camMgr.StopAll()

	sessionSecret := strings.TrimSpace(cfg.Auth.SessionSecret)
	if sessionSecret == "" {
		sessionSecret, err = auth.LoadOrCreateSessionSecret(filepath.Join(cfg.Storage.Path, ".session_secret"))
		if err != nil {
			log.Fatalf("erro ao preparar segredo de sessão: %v", err)
		}
	}
	authMgr := auth.NewManagerWithConfig(cfg.Auth.Username, cfg.Auth.PasswordHash, sessionSecret, db)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go st.RunIndexer(ctx, 30*time.Second)
	go st.RunCleanupLoop(ctx, 2*time.Minute)
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			_ = db.PruneExpiredRevokedSessions()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()

	frontendDir := "web/frontend/dist"
	srv := api.NewServerWithManager(cfg, db, st, camMgr, authMgr, frontendDir)

	httpServer := &http.Server{
		Addr:              fmt.Sprintf(":%d", cfg.Server.Port),
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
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
	_ = httpServer.Shutdown(shutdownCtx)
	cancel()
	camMgr.StopAll()
	log.Println("encerrado com sucesso")
}
