package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/0xProgress/wagopher/internal/bot"
	"github.com/0xProgress/wagopher/internal/plugin"
	"github.com/0xProgress/wagopher/internal/store"
	"github.com/0xProgress/wagopher/internal/web"
	"github.com/0xProgress/wagopher/plugins"
)

const (
	logWindowDuration = 6 * time.Hour
)

type rotatingWindowWriter struct {
	mu       sync.Mutex
	dir      string
	prefix   string
	window   time.Duration
	maxBytes int64

	file          *os.File
	written       int64
	currentBucket time.Time
	part          int
}

func newRotatingWindowWriter(dir, prefix string, window time.Duration, maxBytes int64) (*rotatingWindowWriter, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("create log dir: %w", err)
	}
	w := &rotatingWindowWriter{
		dir:      dir,
		prefix:   prefix,
		window:   window,
		maxBytes: maxBytes,
	}
	if err := w.rotateIfNeeded(time.Now(), false); err != nil {
		return nil, err
	}
	return w, nil
}

func bucketStart(t time.Time, window time.Duration) time.Time {
	loc := t.Location()
	sec := int64(window.Seconds())
	if sec <= 0 {
		return t
	}
	epoch := t.Unix()
	bucketEpoch := (epoch / sec) * sec
	return time.Unix(bucketEpoch, 0).In(loc)
}

func (w *rotatingWindowWriter) openFile(bucket time.Time, part int, now time.Time) error {
	if w.file != nil {
		_ = w.file.Close()
		w.file = nil
	}

	stamp := bucket.Format("2006-01-02_15-04")
	var name string
	if part == 0 {
		name = fmt.Sprintf("%s-%s.log", w.prefix, stamp)
	} else {
		name = fmt.Sprintf("%s-%s-part%d.log", w.prefix, stamp, part+1)
	}

	fullPath := filepath.Join(w.dir, name)
	f, err := os.OpenFile(fullPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open log file %s: %w", fullPath, err)
	}

	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("stat log file %s: %w", fullPath, err)
	}

	w.file = f
	w.written = info.Size()
	w.currentBucket = bucket
	w.part = part
	_ = now
	return nil
}

func (w *rotatingWindowWriter) rotateIfNeeded(now time.Time, forceSizeSplit bool) error {
	bucket := bucketStart(now, w.window)

	// New 6-hour window: reset part counter and open new file.
	if w.file == nil || !bucket.Equal(w.currentBucket) {
		return w.openFile(bucket, 0, now)
	}

	// Same 6-hour window, but size cap reached: open next part file.
	if forceSizeSplit && w.maxBytes > 0 && w.written >= w.maxBytes {
		return w.openFile(bucket, w.part+1, now)
	}

	return nil
}

func (w *rotatingWindowWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	now := time.Now()
	if err := w.rotateIfNeeded(now, false); err != nil {
		return 0, err
	}
	if w.maxBytes > 0 && w.written+int64(len(p)) > w.maxBytes && w.written > 0 {
		if err := w.rotateIfNeeded(now, true); err != nil {
			return 0, err
		}
	}

	n, err := w.file.Write(p)
	w.written += int64(n)
	return n, err
}

func (w *rotatingWindowWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func setupLogger(logDir string, maxBytes int64, stdoutToo bool) (*slog.Logger, func() error, error) {
	rotWriter, err := newRotatingWindowWriter(logDir, "wagopher", logWindowDuration, maxBytes)
	if err != nil {
		return nil, nil, err
	}

	var out io.Writer = rotWriter
	if stdoutToo {
		out = io.MultiWriter(os.Stdout, rotWriter)
	}

	logger := slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	return logger, rotWriter.Close, nil
}

func main() {
	logDir := flag.String("log-dir", envOrDefault("WAGOPHER_LOG_DIR", "logs"), "Directory for rotating 6h log files")
	maxLogMB := flag.Int64("log-max-mb", 10, "Max log file size in MiB before splitting within a 6h window")
	stdoutLogs := flag.Bool("log-stdout", false, "Also print structured logs to stdout")
	dbPath := flag.String("db", envOrDefault("WAGOPHER_DB", "wagopher.db"), "SQLite database path")
	addr := flag.String("addr", envOrDefault("WAGOPHER_ADDR", ":8080"), "HTTP listen address")
	flag.Parse()

	maxBytes := max(*maxLogMB, 1) * 1024 * 1024
	logger, closeLogs, err := setupLogger(*logDir, maxBytes, *stdoutLogs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init logger: %v\n", err)
		os.Exit(1)
	}
	defer func() {
		if closeErr := closeLogs(); closeErr != nil {
			fmt.Fprintf(os.Stderr, "close logger: %v\n", closeErr)
		}
	}()

	slog.SetDefault(logger)

	if err := run(logger, *dbPath, *addr); err != nil {
		logger.Error("fatal error", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger, dbPath, addr string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, dbPath)
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			logger.Error("failed to close store", "err", closeErr)
		}
	}()

	registry := plugin.DefaultRegistry()

	mgr, err := bot.NewManager(ctx, db, registry, logger)
	if err != nil {
		return fmt.Errorf("initialize bot manager: %w", err)
	}

	plugins.BindStore(db)
	mgr.Subscribe(plugins.OnEvent)

	if err := mgr.Start(ctx); err != nil {
		return fmt.Errorf("start bot sessions: %w", err)
	}

	srv := web.NewServer(db, registry, mgr, logger)
	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("web server listening", "addr", addr)
		if serveErr := httpServer.ListenAndServe(); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case serveErr := <-errCh:
		if serveErr != nil {
			logger.Error("web server error", "err", serveErr)
		}
		stop()
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		logger.Error("http shutdown error", "err", err)
	}

	if err := mgr.Stop(shutdownCtx); err != nil {
		logger.Error("bot manager stop error", "err", err)
	}

	logger.Info("shutdown complete")
	return nil
}

func envOrDefault(key, fallback string) string {
	if val, ok := os.LookupEnv(key); ok && val != "" {
		return val
	}
	return fallback
}
