package main

import (
	"context"
	"testing"
	"time"
)

func TestSleepStatus(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	db := newTestDB(ctx, t)
	q := New(db)
	now := time.Date(2026, time.June, 1, 18, 30, 0, 0, time.UTC)
	check := func(busy bool, wake string) {
		t.Helper()

		status, err := getSleepStatus(ctx, q, now)
		must(t, err)

		var got string
		if status.WakeAt != nil {
			got = status.WakeAt.Format(time.RFC3339)
		}

		if status.Busy != busy || got != wake {
			t.Fatalf("got busy=%v wake=%q, want busy=%v wake=%q", status.Busy, got, busy, wake)
		}
	}

	_, err := db.ExecContext(ctx, `
		INSERT INTO recurring_reminders (cron, timezone, end_at, prompt) VALUES
			('*/5 * * * *', 'UTC', '2026-06-02T00:00:00Z', 'poll'),
			('0 12 * * *', 'America/Los_Angeles', '2026-06-01T18:59:00Z', 'ends before noon')`)
	must(t, err)
	check(false, "")

	_, err = db.ExecContext(ctx, `
		INSERT INTO recurring_reminders (cron, timezone, end_at, prompt) VALUES
			('0 */6 * * *', 'America/Los_Angeles', '2026-06-01T19:00:00Z', 'noon')`)
	must(t, err)
	check(false, "2026-06-01T19:00:00Z")

	_, err = db.ExecContext(ctx, `
		INSERT INTO reminders (fire_at, prompt) VALUES
			('2026-06-01T20:00:00Z', 'later'),
			('2026-06-01T11:45:00-07:00', 'first')`)
	must(t, err)
	check(false, "2026-06-01T18:45:00Z")

	inbox := newTestInboxWithDB(ctx, t, db)
	must(t, inbox.Enqueue(ctx, PriorityTrigger, sourceTrigger, "work", "", ""))
	check(true, "2026-06-01T18:45:00Z")

	item, err := inbox.ClaimBackground(ctx)
	must(t, err)
	check(true, "2026-06-01T18:45:00Z")
	must(t, inbox.Complete(ctx, item.ID))
	check(false, "2026-06-01T18:45:00Z")
}
