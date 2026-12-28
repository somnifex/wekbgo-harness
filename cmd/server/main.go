// Package main is the main package for the WeKBGo server
// It contains the main function and the entry point for the server
//
// @title           WeKBGo API
// @version         1.0
// @description     WeKBGo 知识库管理系统 API 文档
// @termsOfService  http://swagger.io/terms/
//
// @contact.name   WeKBGo GitHub
// @contact.url    https://github.com/somnifex/wekbgo
//
// @BasePath  /api/v1
//
// @securityDefinitions.apikey Bearer
// @in header
// @name Authorization
// @description 用户登录认证：输入 Bearer {token} 格式的 JWT 令牌

// @securityDefinitions.apikey ApiKeyAuth
// @in header
// @name X-API-Key
package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/somnifex/wekbgo/internal/application/service"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/container"
	"github.com/somnifex/wekbgo/internal/envfile"
	"github.com/somnifex/wekbgo/internal/handler"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/router"
	"github.com/somnifex/wekbgo/internal/runtime"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/somnifex/wekbgo/internal/utils"
)

func main() {
	// Load dotenv configuration before any container provider reads it.
	// Explicit ENV_FILE is honored on every build; automatic .env.lite
	// discovery is scoped to Lite builds (internal/handler.Edition is
	// injected at build time), so a standard binary built in the repo root
	// never picks up Lite defaults. Process variables remain authoritative.
	if err := envfile.Load(handler.Edition == "lite"); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %v\n", err)
	}
	// Dotenv loading happens after the logger package initialized, so
	// re-apply file-based LOG_LEVEL / LOG_PATH (mirrors cmd/desktop).
	logger.ConfigureFromEnv()
	// Set Gin mode
	if os.Getenv("GIN_MODE") == "release" {
		gin.SetMode(gin.ReleaseMode)
	} else {
		gin.SetMode(gin.DebugMode)
	}
	// Mute Gin's per-route registration spam (one line per route × ~150
	// routes) — replaced by a single summary printed after router build.
	runtime.SilenceGinRouteSpam()
	// Print the env banner before container build so operators see what
	// config landed even when DB / storage init fails.
	runtime.LogStartupEnv(context.Background())
	if _, err := utils.ParseAESKey(os.Getenv("SYSTEM_AES_KEY")); err != nil {
		logger.Fatalf(context.Background(), "%v", err)
		return
	}
	runtime.MarkServerStarted()

	// Build dependency injection container
	c := container.BuildContainer(runtime.GetContainer())

	// One-shot bootstrap hooks (e.g. promote env-named user to system
	// admin). Best-effort: never aborts startup — see bootstrap.go.
	runStartupBootstrap(c)

	// Run application
	err := c.Invoke(func(
		cfg *config.Config,
		router *gin.Engine,
		resourceCleaner interfaces.ResourceCleaner,
		workers *router.WorkerLifecycle,
		systemSettingSvc interfaces.SystemSettingService,
		modelCatalogSvc *service.ModelCatalogService,
	) error {
		// Create HTTP server
		server := &http.Server{
			Handler:           router,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		}

		addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
		listener, err := listenWithRetry(addr, 10, 300*time.Millisecond)
		if err != nil {
			return fmt.Errorf("failed to start server: %v", err)
		}

		ctx, done := context.WithCancel(context.Background())
		modelCatalogSvc.Start(ctx)

		// Start the system_settings pubsub subscriber. Runs in its own
		// goroutine and exits when ctx is cancelled at shutdown. Best-
		// effort: an error here only warns (Redis may legitimately be
		// disabled in lite-mode deployments — the service no-ops in
		// that case anyway).
		if err := systemSettingSvc.SubscribeRedis(ctx); err != nil {
			logger.Warnf(ctx, "[system_settings] subscribe failed: %v", err)
		}

		signals := make(chan os.Signal, 2)
		signal.Notify(signals, shutdownSignals...)
		defer signal.Stop(signals)
		serveDone := make(chan error, 1)
		runtime.LogGinRouteCount(ctx)
		logger.Infof(ctx, "Server is running at %s", addr)
		go func() { serveDone <- server.Serve(listener) }()

		var serveErr error
		select {
		case sig := <-signals:
			logger.Infof(ctx, "Received signal: %v, starting server shutdown...", sig)
		case err := <-serveDone:
			if err != http.ErrServerClosed {
				serveErr = err
			}
		}
		drainBudget, cleanupBudget := runtime.ShutdownBudgets(cfg.Server.ShutdownTimeout)
		shutdownCtx, stopDrain := context.WithTimeout(context.Background(), drainBudget)
		defer stopDrain()
		go func() {
			select {
			case sig := <-signals:
				logger.Warnf(ctx, "Received second signal: %v, forcing shutdown...", sig)
				_ = server.Close()
				stopDrain()
			case <-shutdownCtx.Done():
			}
		}()
		workers.Stop()
		if err := server.Shutdown(shutdownCtx); err != nil {
			logger.Errorf(ctx, "Server forced to shutdown: %v", err)
			_ = server.Close()
		}
		stopDrain()
		done()
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), cleanupBudget)
		defer cleanupCancel()
		if err := workers.WaitWithin(cleanupCtx); err != nil {
			logger.Warnf(cleanupCtx, "Worker shutdown deadline reached: %v", err)
		}
		if errs := resourceCleaner.Cleanup(cleanupCtx); len(errs) > 0 {
			logger.Errorf(cleanupCtx, "Errors occurred during resource cleanup: %v", errs)
		}
		logger.Info(context.Background(), "Server has exited")
		return serveErr
	})
	if err != nil {
		// Invoke may fail before entering the server callback (e.g. during
		// router construction). Both wait and cleanup are safe to repeat.
		_ = c.Invoke(func(workers *router.WorkerLifecycle, cleaner interfaces.ResourceCleaner) {
			ctx, cancel := context.WithTimeout(context.Background(), runtime.CleanupBudget)
			defer cancel()
			_ = workers.WaitWithin(ctx)
			cleaner.Cleanup(ctx)
		})
		logger.Fatalf(context.Background(), "Failed to run application: %v", err)
	}
}
