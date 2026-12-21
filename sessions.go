package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Background runs never resume, and MCP keys don't survive a restart.
func (s services) initSessions(ctx context.Context, cfg *Config) error {
	for _, dir := range []string{cfg.BackgroundPi.SessionDir, cfg.MCPPi.SessionDir} {
		if filepath.Clean(dir) == filepath.Clean(cfg.Pi.SessionDir) || filepath.Clean(dir) == filepath.Clean(cfg.VoicePi.SessionDir) {
			return fmt.Errorf("temporary session directory %q overlaps chat or voice", dir)
		}

		if err := clearTranscripts(dir); err != nil {
			return err
		}
	}

	if !cfg.Pi.Ephemeral {
		return nil
	}

	// Discard transcripts from before memory was turned off, including
	// voice transcripts when the HTTP listener is disabled.
	for _, dir := range []string{cfg.Pi.SessionDir, cfg.VoicePi.SessionDir} {
		if err := clearTranscripts(dir); err != nil {
			return err
		}
	}

	s.worker.lastUse = time.Time{}

	return s.worker.inbox.queries.ClearOutbox(ctx)
}

// Expire before resolving reply quotes or consulting group history, even
// when the next message beats the reaper's one-minute tick.
func (w *Worker) beginChat(ctx context.Context) {
	if !w.piCfg.Ephemeral {
		return
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	w.beginSession(ctx)
}

// Only touch the MCP map between requests. The worker owns it during a turn.
// Return true if there is no further process reaping to do.
func (w *Worker) reapSessions(ctx context.Context) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.currentCancel != nil {
		return true
	}

	if w.mcpSessions != nil {
		w.mcpSessions.expire()
	}

	if w.piCfg.Ephemeral && w.sessionEnded() {
		w.forget(ctx)
	}

	return w.piCfg.Ephemeral || w.piCfg.IdleTimeout <= 0
}

func (w *Worker) sessionEnded() bool {
	return (w.pi != nil && !w.pi.IsAlive()) ||
		(!w.lastUse.IsZero() && w.piCfg.IdleTimeout > 0 && time.Since(w.lastUse) > w.piCfg.IdleTimeout)
}

func (w *Worker) beginSession(ctx context.Context) {
	if !w.piCfg.Ephemeral {
		return
	}

	if w.currentCancel == nil && w.sessionEnded() {
		w.forget(ctx)
	}

	if w.lastUse.IsZero() {
		w.lastUse = time.Now()
	}
}

// The caller holds mu. Pi keeps the transcript in memory, so only the
// chat worker's reply cache and group history need explicit cleanup.
func (w *Worker) forget(ctx context.Context) {
	if w.pi != nil {
		w.pi.Kill()
		w.pi = nil
	}

	w.lastUse = time.Time{}
	if w.voice {
		return
	}

	w.app.mu.Lock()
	clear(w.app.groupHistory)
	w.app.mu.Unlock()

	if err := w.inbox.queries.ClearOutbox(context.WithoutCancel(ctx)); err != nil {
		slog.Error("clearing reply cache", "error", err)
	}
}

func removeIfPresent(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("removing session file: %w", err)
	}

	return nil
}

func removeTranscript(path string) {
	if err := removeIfPresent(path); err != nil {
		slog.Error("removing transcript", "error", err)
	}
}

// Session directories can also contain unrelated files. Only remove Pi
// transcripts, never subdirectories, symlinks or arbitrary JSONL data.
func clearTranscripts(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("listing transcripts: %w", err)
	}

	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}

		path := filepath.Join(dir, entry.Name())

		f, err := os.Open(path)
		if err != nil {
			return fmt.Errorf("opening transcript: %w", err)
		}

		var header struct {
			Type string `json:"type"`
		}

		err = json.NewDecoder(f).Decode(&header)
		f.Close()

		if err == nil && header.Type == "session" {
			if err := removeIfPresent(path); err != nil {
				return err
			}
		}
	}

	return nil
}
