package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/robfig/cron/v3"
)

type sleepStatus struct {
	Busy   bool       `json:"busy"`
	WakeAt *time.Time `json:"wake_at"`
}

func printSleepStatus(ctx context.Context) error {
	env := envReader{getenv: os.Getenv}
	path := filepath.Join(env.sessionDir(), barnabyDBFile)

	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer db.Close()

	status, err := getSleepStatus(ctx, New(db), time.Now())
	if err != nil {
		return err
	}

	if err := json.NewEncoder(os.Stdout).Encode(status); err != nil {
		return fmt.Errorf("write sleep status: %w", err)
	}

	return nil
}

func getSleepStatus(ctx context.Context, q *Queries, now time.Time) (sleepStatus, error) {
	// Background triggers stay in the inbox until their turn finishes.
	count, err := q.CountInbox(ctx)
	if err != nil {
		return sleepStatus{}, fmt.Errorf("count inbox: %w", err)
	}

	status := sleepStatus{Busy: count > 0}

	due, err := q.NextReminder(ctx)
	if err == nil {
		at := time.Unix(due, 0).UTC()
		status.WakeAt = &at
	} else if !errors.Is(err, sql.ErrNoRows) {
		return sleepStatus{}, fmt.Errorf("next reminder: %w", err)
	}

	series, err := q.ListRecurringReminders(ctx)
	if err != nil {
		return sleepStatus{}, fmt.Errorf("list recurring reminders: %w", err)
	}

	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	for _, reminder := range series {
		occurrence, _ := nextRecurringReminder(parser, reminder, now)

		next := occurrence.at
		if next.IsZero() || occurrence.schedule.Next(next).Sub(next) < 6*time.Hour {
			continue
		}

		if status.WakeAt == nil || next.Before(*status.WakeAt) {
			at := next.UTC()
			status.WakeAt = &at
		}
	}

	return status, nil
}
