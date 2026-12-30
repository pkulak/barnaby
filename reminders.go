package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/robfig/cron/v3"
)

func migrateReminderState(ctx context.Context, db *sql.DB) error {
	var exists bool
	if err := db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM pragma_table_info('recurring_reminders') WHERE name = 'state')`,
	).Scan(&exists); err != nil {
		return fmt.Errorf("checking recurring_reminders columns: %w", err)
	}

	if exists {
		return nil
	}

	if _, err := db.ExecContext(ctx, "ALTER TABLE recurring_reminders ADD COLUMN state TEXT"); err != nil {
		return fmt.Errorf("adding recurring_reminders.state: %w", err)
	}

	return nil
}

// reminderTick is how often we poll the reminder tables for due items.
const (
	reminderTick        = 1 * time.Minute
	recurringInboxLimit = 5
)

// reminderLoop polls the reminder tables and enqueues any due reminders as
// trigger items. One-shot reminders are deleted when claimed. Recurring
// reminders only fire when their cron expression matches the current minute;
// missed minutes are intentionally not replayed.
func reminderLoop(ctx context.Context, w *Worker) {
	slog.Info("reminder dispatcher started", "tick", reminderTick)

	ticker := time.NewTicker(reminderTick)
	defer ticker.Stop()

	// Fire once immediately so already-due reminders don't wait a full tick
	// after process start.
	dispatchDueReminders(ctx, w)
	dispatchRecurringReminders(ctx, w, time.Now())

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			dispatchDueReminders(ctx, w)
			dispatchRecurringReminders(ctx, w, time.Now())
		}
	}
}

func dispatchRecurringReminders(ctx context.Context, w *Worker, now time.Time) {
	reminders, err := w.inbox.queries.ListRecurringReminders(ctx)
	if err != nil {
		slog.Error("recurring reminder: failed to list reminders", "error", err)

		return
	}

	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

	for _, reminder := range reminders {
		occurrence, removeReason := nextRecurringReminder(parser, reminder, now)
		if removeReason != "" {
			removeRecurringReminder(ctx, w, reminder, removeReason)

			continue
		}

		scheduledAt := occurrence.at
		if !scheduledAt.Equal(now.Truncate(time.Minute)) {
			continue
		}

		inboxSize, err := w.inbox.CountBackground(ctx)
		if err != nil {
			slog.Error("recurring reminder: failed to count inbox, skipping", "id", reminder.ID, "error", err)

			continue
		}

		if inboxSize >= recurringInboxLimit {
			slog.Info("recurring reminder: inbox full, skipping", "id", reminder.ID, "inbox_size", inboxSize)

			continue
		}

		content := recurringPrompt(reminder, scheduledAt, now)

		if err := w.inbox.Enqueue(ctx, PriorityTrigger, sourceTrigger, content, "", ""); err != nil {
			slog.Error("recurring reminder: failed to enqueue, skipping", "id", reminder.ID, "error", err)

			continue
		}

		slog.Info("recurring reminder: firing", "id", reminder.ID, "scheduled_at", scheduledAt)
		w.Notify()
	}
}

func recurringPrompt(reminder RecurringReminders, scheduledAt, now time.Time) string {
	var state string
	if reminder.State.Valid {
		state = "State: " + reminder.State.String + "\n"
	}

	return fmt.Sprintf(
		"Recurring reminder:\nSeries ID: %d\nCron: %s\nTimezone: %s\nScheduled for: %s\nDispatched at: %s\n%sTo cancel future occurrences, use remind_cancel with id %d and recurring true.\n\nReminder:\n%s",
		reminder.ID,
		reminder.Cron,
		reminder.Timezone,
		scheduledAt.Format(time.RFC3339),
		now.UTC().Format(time.RFC3339),
		state,
		reminder.ID,
		reminder.Prompt,
	)
}

type recurringOccurrence struct {
	at       time.Time
	schedule cron.Schedule
}

func nextRecurringReminder(parser cron.Parser, reminder RecurringReminders, now time.Time) (recurringOccurrence, string) {
	if len(strings.Fields(reminder.Cron)) != 5 {
		return recurringOccurrence{}, "invalid cron expression"
	}

	if reminder.Timezone == "" || reminder.Timezone == "Local" {
		return recurringOccurrence{}, "invalid timezone"
	}

	location, err := time.LoadLocation(reminder.Timezone)
	if err != nil {
		return recurringOccurrence{}, "invalid timezone"
	}

	scheduledAt := now.In(location).Truncate(time.Minute)

	schedule, err := parser.Parse(reminder.Cron)
	if err != nil {
		return recurringOccurrence{}, "invalid cron expression"
	}

	// Include this minute: the dispatcher may not have ticked yet.
	next := schedule.Next(scheduledAt.Add(-time.Minute))

	if reminder.EndAt.Valid {
		endAt, err := time.Parse(time.RFC3339, reminder.EndAt.String)
		if err != nil {
			return recurringOccurrence{}, "invalid end time"
		}

		if scheduledAt.After(endAt) {
			return recurringOccurrence{}, "end time passed"
		}

		if next.After(endAt) {
			return recurringOccurrence{}, ""
		}
	}

	return recurringOccurrence{at: next, schedule: schedule}, ""
}

func removeRecurringReminder(ctx context.Context, w *Worker, reminder RecurringReminders, reason string) {
	if err := w.inbox.queries.DeleteRecurringReminder(ctx, reminder.ID); err != nil {
		slog.Error("recurring reminder: failed to delete", "id", reminder.ID, "reason", reason, "error", err)

		return
	}

	slog.Info("recurring reminder: deleted", "id", reminder.ID, "reason", reason)
}

func dispatchDueReminders(ctx context.Context, w *Worker) {
	now := time.Now().UTC().Format(time.RFC3339)

	due, err := w.inbox.queries.DueReminders(ctx, now)
	if err != nil {
		slog.Error("reminder: failed to query due reminders", "error", err)

		return
	}

	for _, r := range due {
		slog.Info("reminder: firing", "id", r.ID, "fire_at", r.FireAt)

		content := fmt.Sprintf("Reminder (set for %s): %s", r.FireAt, r.Prompt)

		if err := w.inbox.Enqueue(ctx, PriorityTrigger, sourceTrigger, content, "", ""); err != nil {
			// DueReminders is DELETE…RETURNING, so the row is already gone.
			// Re-insert it so the next tick retries instead of silently
			// dropping the reminder.
			slog.Error("reminder: failed to enqueue, re-inserting", "id", r.ID, "error", err)

			if rerr := w.inbox.queries.InsertReminder(ctx, InsertReminderParams{
				FireAt: r.FireAt,
				Prompt: r.Prompt,
			}); rerr != nil {
				slog.Error("reminder: re-insert failed, reminder lost", "id", r.ID, "error", rerr)
			}

			continue
		}

		w.Notify()
	}
}
