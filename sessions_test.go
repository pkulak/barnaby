package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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

	cfg := &Config{
		Pi:           PiConfig{SessionDir: t.TempDir()},
		VoicePi:      PiConfig{SessionDir: t.TempDir()},
		BackgroundPi: PiConfig{SessionDir: t.TempDir()},
		MCPPi:        PiConfig{SessionDir: t.TempDir()},
	}
	chat := transcript(t, cfg.Pi.SessionDir)
	voice := transcript(t, cfg.VoicePi.SessionDir)
	background := transcript(t, cfg.BackgroundPi.SessionDir)
	mcp := transcript(t, cfg.MCPPi.SessionDir)
	other := filepath.Join(cfg.Pi.SessionDir, "events.jsonl")
	must(t, os.WriteFile(other, []byte(`{"type":"other"}`), 0o600))

	old := filepath.Join(cfg.Pi.SessionDir, "z.jsonl")
	must(t, os.WriteFile(old, []byte(`{"type":"session"}`), 0o600))

	past := time.Now().Add(-time.Hour)
	must(t, os.Chtimes(old, past, past))

	must(t, initSessions(cfg))
	assertDeleted(t, background)
	assertDeleted(t, mcp)

	_, err := os.Stat(old)
	must(t, err)

	cfg.Pi.Ephemeral = true
	must(t, initSessions(cfg))
	assertDeleted(t, old)

	for _, path := range []string{chat, voice, other} {
		_, err := os.Stat(path)
		must(t, err)
	}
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
	path := transcript(t, w.piCfg.SessionDir)
	w.processItem(ctx, Inbox{Source: sourceRoomContext, Content: "hi"})
	app.outbox.Put(ctx, testRoom, "id", "hi")
	app.recordHistory(ctx, testRoom, "id", "alice", false, "hi")
	w.forceIdle()
	w.reapIfIdle(ctx)

	if w.IsActive() || app.outbox.Get(ctx, testRoom, "id") != "hi" {
		t.Fatal("idle shutdown should keep chat context")
	}

	_, err := os.Stat(path)
	must(t, err)
	_, err = w.ensurePi(ctx)
	must(t, err)
	writeIdleSession(t, w, "40000", 6)
	w.forceIdle()
	w.reapIfIdle(ctx)
	assertDeleted(t, path)

	if w.IsActive() || app.outbox.Get(ctx, testRoom, "id") != "" {
		t.Fatal("chat context survived rotation")
	}

	path = transcript(t, w.piCfg.SessionDir)

	app.outbox.Put(ctx, testRoom, "id", "again")
	w.Restart(ctx)
	assertDeleted(t, path)

	if app.outbox.Get(ctx, testRoom, "id") != "" {
		t.Fatal("chat cache survived restart")
	}
}

func TestChatRotationAcrossRestart(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"ephemeral", "memory"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			ctx := t.Context()
			path := filepath.Join(t.TempDir(), "barnaby.db")
			db := newTestDBAt(ctx, t, path)
			w := newFakePiWorker(t)
			w.inbox = newTestInboxWithDB(ctx, t, db)
			w.piCfg.Ephemeral = mode == "ephemeral"
			w.piCfg.CompactOnIdle = true
			w.piCfg.IdleTimeout = time.Hour
			app := NewApp(&mockMatrix{}, w, w.inbox, db)
			app.recordHistory(ctx, testRoom, "1", "Alice", false, "Which train?")
			app.recordHistory(ctx, testRoom, "", "Barnaby", true, "The 8:15.")
			app.recordHistory(ctx, familyRoom, "2", "Bob", false, "private")

			_, err := w.ensurePi(ctx)
			must(t, err)
			writeIdleSession(t, w, "40000", 6)
			w.forceIdle()
			w.reapIfIdle(ctx)
			must(t, db.Close())

			db = newTestDBAt(ctx, t, path)
			w = NewWorker(newTestInboxWithDB(ctx, t, db), w.piCfg)
			app = NewApp(&mockMatrix{}, w, w.inbox, db)
			app.recordHistory(ctx, testRoom, "3", "Alice", false, "Tomorrow?")
			app.recordHistory(ctx, testRoom, "4", "Alice", false, "later")

			item := Inbox{ConversationID: testRoom, MessageID: "3"}
			got := w.afterRotation(ctx, item, "Tomorrow?")

			if !w.freshStart || !strings.Contains(got, "Which train?") || !strings.Contains(got, "The 8:15.") ||
				strings.Contains(got, "private") || strings.Contains(got, "later") || strings.Count(got, "Tomorrow?") != 1 {
				t.Fatalf("unexpected first prompt after rotation: %s", got)
			}

			if got := w.afterRotation(ctx, item, "next"); got != "next" {
				t.Fatalf("repeated history: %s", got)
			}

			w.Restart(ctx)
			history, err := w.inbox.queries.RoomHistory(ctx, testRoom)
			must(t, err)

			if len(history) != 0 {
				t.Fatal("explicit restart kept room history")
			}
		})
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
	w.inbox = app.inbox
	_, err := w.ensurePi(ctx)
	must(t, err)
	path := transcript(t, w.piCfg.SessionDir)
	w.Restart(ctx)
	assertDeleted(t, path)

	if w.IsActive() || app.outbox.Get(ctx, testRoom, "id") != "hello" {
		t.Fatal("voice restart should stop only voice")
	}
}
