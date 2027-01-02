package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
)

// Background runs never resume, and MCP keys don't survive a restart.
func initSessions(cfg *Config) error {
	var persistent []string

	for _, dir := range []string{cfg.Pi.SessionDir, cfg.VoicePi.SessionDir} {
		if dir != "" {
			persistent = append(persistent, filepath.Clean(dir))
		}
	}

	for _, dir := range []string{cfg.BackgroundPi.SessionDir, cfg.MCPPi.SessionDir} {
		if dir == "" {
			continue
		}

		if slices.Contains(persistent, filepath.Clean(dir)) {
			return fmt.Errorf("temporary session directory %q overlaps chat or voice", dir)
		}

		if err := pruneTranscripts(dir, false); err != nil {
			return err
		}
	}

	if !cfg.Pi.Ephemeral {
		return nil
	}

	for _, dir := range persistent {
		if err := pruneTranscripts(dir, true); err != nil {
			return err
		}
	}

	return nil
}

// Only touch the MCP map between requests. The worker owns it during a turn.
// Return true if there is no further process reaping to do.
func (w *Worker) reapSessions() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.currentCancel != nil {
		return true
	}

	if w.mcpSessions != nil {
		w.mcpSessions.expire()
	}

	return w.piCfg.IdleTimeout <= 0
}

// The caller holds mu so Pi can't resume the transcript during deletion.
func (w *Worker) forget(ctx context.Context) {
	if w.pi != nil {
		w.pi.Kill()
		w.pi = nil
	}

	if err := pruneTranscripts(w.piCfg.SessionDir, false); err != nil {
		slog.Error("deleting session transcripts", "dir", w.piCfg.SessionDir, "error", err)
		w.freshStart = true
	}

	if w.voice {
		return
	}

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

func pruneTranscripts(dir string, keepLatest bool) error {
	files, err := transcripts(dir)
	if err != nil {
		return err
	}

	if keepLatest && len(files) > 0 {
		slices.SortFunc(files, func(a, b os.FileInfo) int {
			return b.ModTime().Compare(a.ModTime())
		})

		files = files[1:]
	}

	for _, file := range files {
		if err := removeIfPresent(filepath.Join(dir, file.Name())); err != nil {
			return err
		}
	}

	return nil
}

// Session directories can also contain unrelated files. Only remove Pi
// transcripts, never subdirectories, symlinks or arbitrary JSONL data.
func transcripts(dir string) ([]os.FileInfo, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("listing transcripts: %w", err)
	}

	var files []os.FileInfo

	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".jsonl" {
			continue
		}

		f, err := os.Open(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("opening transcript: %w", err)
		}

		var header struct {
			Type string `json:"type"`
		}

		err = json.NewDecoder(f).Decode(&header)
		f.Close()

		if err != nil || header.Type != "session" {
			continue
		}

		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("checking transcript timestamp: %w", err)
		}

		files = append(files, info)
	}

	return files, nil
}
