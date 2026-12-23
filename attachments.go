package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"maunium.net/go/mautrix/id"
)

func (q *Queries) SaveAttachment(ctx context.Context, room id.RoomID, event id.EventID) (string, error) {
	// Replayed events return their original reference. Only a collision
	// with a different event leaves RETURNING empty.
	for {
		ref, err := q.RegisterAttachment(ctx, RegisterAttachmentParams{
			Ref:     strings.ToLower(rand.Text()[:6]),
			RoomID:  string(room),
			EventID: string(event),
		})
		if !errors.Is(err, sql.ErrNoRows) {
			return ref, err
		}
	}
}

func (q *Queries) ResolveAttachment(ctx context.Context, ref string) (id.RoomID, id.EventID, error) {
	row, err := q.GetAttachment(ctx, ref)
	if err != nil {
		return "", "", fmt.Errorf("looking up attachment %q: %w", ref, err)
	}

	return id.RoomID(row.RoomID), id.EventID(row.EventID), nil
}
