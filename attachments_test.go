package main

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
)

func TestAttachmentReferenceAcrossRestart(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "barnaby.db")
	db := newTestDBAt(ctx, t, path)
	q := New(db)
	ref, err := q.SaveAttachment(ctx, "!room:test", "$photo")
	must(t, err)

	if len(ref) != 6 {
		t.Fatalf("expected six-character reference, got %q", ref)
	}

	must(t, q.ClearOutbox(ctx))
	must(t, q.ClearRoomHistory(ctx))
	must(t, db.Close())

	q = New(newTestDBAt(ctx, t, path))
	replayed, err := q.SaveAttachment(ctx, "!room:test", "$photo")
	must(t, err)

	if replayed != ref {
		t.Fatalf("replay changed reference from %q to %q", ref, replayed)
	}

	_, err = q.RegisterAttachment(ctx, RegisterAttachmentParams{Ref: ref, RoomID: "!other:test", EventID: "$other"})
	if !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("collision: got %v, want no rows", err)
	}

	room, event, err := q.ResolveAttachment(ctx, ref)
	must(t, err)

	if room != "!room:test" || event != "$photo" {
		t.Fatalf("reference resolved to %s %s", room, event)
	}

	if _, _, err := q.ResolveAttachment(ctx, "$photo"); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("unexpected lookup result for raw event ID: %v", err)
	}
}
