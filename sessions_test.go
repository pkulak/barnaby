package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func transcript(t *testing.T, dir string) string {
	t.Helper()
	must(t, os.MkdirAll(dir, 0o750))
	path := filepath.Join(dir, "session.jsonl")
	must(t, os.WriteFile(path, []byte(`{"type":"session"}`+"\n"), 0o600))

	return path
}

func assertDeleted(t *testing.T, path string) {
	t.Helper()

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be deleted, stat: %v", path, err)
	}
}

func TestEphemeralStartup(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	app := newTestAppWithMatrix(t, &mockMatrix{})
	w := app.worker
	w.piCfg.IdleTimeout = time.Hour
	cfg := &Config{
		Pi:           w.piCfg,
		VoicePi:      PiConfig{SessionDir: t.TempDir()},
		BackgroundPi: PiConfig{SessionDir: t.TempDir()},
		MCPPi:        PiConfig{SessionDir: t.TempDir()},
	}
	svc := services{worker: w}
	chat := transcript(t, cfg.Pi.SessionDir)
	voice := transcript(t, cfg.VoicePi.SessionDir)
	background := transcript(t, cfg.BackgroundPi.SessionDir)
	mcp := transcript(t, cfg.MCPPi.SessionDir)
	other := filepath.Join(cfg.Pi.SessionDir, "events.jsonl")
	must(t, os.WriteFile(other, []byte(`{"type":"other"}`), 0o600))

	must(t, svc.initSessions(ctx, cfg))
	assertDeleted(t, background)
	assertDeleted(t, mcp)

	_, err := os.Stat(chat)
	must(t, err)
	_, err = os.Stat(voice)
	must(t, err)

	app.outbox.Put(ctx, testRoom, "id", "hello")

	cfg.Pi.Ephemeral = true
	must(t, svc.initSessions(ctx, cfg))
	assertDeleted(t, chat)
	assertDeleted(t, voice)

	if got := app.outbox.Get(ctx, testRoom, "id"); got != "" {
		t.Fatalf("kept old reply: %q", got)
	}

	_, err = os.Stat(other)
	must(t, err)
}

func TestEphemeralChat(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	app := newTestAppWithMatrix(t, &mockMatrix{})
	w := newFakePiWorker(t)
	w.SetApp(app)
	w.inbox = app.inbox
	w.piCfg.Ephemeral = true
	w.piCfg.CompactOnIdle = true
	w.piCfg.IdleTimeout = time.Hour
	w.beginChat(ctx)
	start := w.lastUse
	w.processItem(ctx, Inbox{Source: sourceRoomContext, Content: "hi"})

	if !w.IsActive() || !w.lastUse.Equal(start) {
		t.Fatal("room context should start Pi without extending the session")
	}

	app.outbox.Put(ctx, testRoom, "id", "hi")
	app.recordHistory(testRoom, "alice", false, "hi")
	w.forceIdle()
	w.reapIfIdle(ctx)

	if w.IsActive() || len(app.groupHistory) > 0 || app.outbox.Get(ctx, testRoom, "id") != "" {
		t.Fatal("chat context survived idle expiration")
	}

	w.processItem(ctx, Inbox{Source: sourceRoomContext, Content: "new"})
	recording := w.pi
	pi, err := w.ensurePi(ctx)
	must(t, err)

	if !pi.IsAlive() || pi != recording {
		t.Fatal("first turn lost the new room context")
	}

	app.outbox.Put(ctx, testRoom, "id", "again")
	pi.Kill()
	w.beginChat(ctx)

	if app.outbox.Get(ctx, testRoom, "id") != "" {
		t.Fatal("chat cache survived Pi exit")
	}

	app.outbox.Put(ctx, testRoom, "id", "again")
	w.Restart(ctx)

	if app.outbox.Get(ctx, testRoom, "id") != "" {
		t.Fatal("chat cache survived restart")
	}
}

func TestEphemeralVoiceDoesNotClearChat(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	app := newTestAppWithMatrix(t, &mockMatrix{})
	app.outbox.Put(ctx, testRoom, "id", "hello")

	w := newFakePiWorker(t)
	w.voice = true
	w.piCfg.Ephemeral = true
	w.piCfg.IdleTimeout = time.Hour
	w.inbox = app.inbox
	_, err := w.ensurePi(ctx)
	must(t, err)
	w.forceIdle()
	w.reapIfIdle(ctx)

	if w.IsActive() || app.outbox.Get(ctx, testRoom, "id") != "hello" {
		t.Fatal("voice expiration should stop only voice")
	}
}
