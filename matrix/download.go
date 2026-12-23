package matrix

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

// AttachmentStore maps short, persistent references to received Matrix events.
type AttachmentStore interface {
	SaveAttachment(ctx context.Context, room id.RoomID, event id.EventID) (string, error)
	ResolveAttachment(ctx context.Context, ref string) (id.RoomID, id.EventID, error)
}

// Only local Pi workers need this endpoint, even when voice and MCP are disabled.
func (b *Backend) startDownloads(ctx context.Context) (func(), error) {
	socket := filepath.Join(b.cfg.SessionBaseDir, "attachments.sock")
	if info, err := os.Lstat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
		os.Remove(socket)
	}

	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listening for attachment requests: %w", err)
	}

	dir, err := os.MkdirTemp("", "barnaby-attachments-")
	if err != nil {
		listener.Close()

		return nil, fmt.Errorf("creating attachment directory: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /download", func(w http.ResponseWriter, r *http.Request) {
		room, message, err := b.cfg.Attachments.ResolveAttachment(r.Context(), r.URL.Query().Get("id"))
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "Unknown attachment. Check the ID in the attachment marker.", http.StatusNotFound)

			return
		}

		if err != nil {
			slog.Error("resolving attachment reference", "error", err)
			http.Error(w, "Could not look up attachment", http.StatusInternalServerError)

			return
		}

		path, err := b.fetchAttachment(r.Context(), room, message, dir)
		if err != nil {
			// #nosec G706 -- slog quotes and escapes untrusted attributes.
			slog.Error("fetching Matrix attachment", "room", room, "event", message, "error", err)
			http.Error(w, "Could not download Matrix attachment", http.StatusBadGateway)

			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprint(w, path) //nolint:gosec // plain text over a local Unix socket
	})

	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}

	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serving attachment downloads", "error", err)
		}
	}()

	go cleanAttachments(ctx, dir, filepath.Join(b.cfg.SessionBaseDir, "attachments"))

	return func() {
		server.Close()
		os.RemoveAll(dir)
	}, nil
}

func (b *Backend) fetchAttachment(ctx context.Context, room id.RoomID, message id.EventID, dir string) (string, error) {
	// The bot may have left since receiving this attachment.
	rooms, err := b.client.JoinedRooms(ctx)
	if err != nil {
		return "", fmt.Errorf("checking room membership: %w", err)
	}

	if !slices.Contains(rooms.JoinedRooms, room) {
		return "", errors.New("not a member of the requested room")
	}

	evt, err := b.client.GetEvent(ctx, room, message)
	if err != nil {
		return "", fmt.Errorf("getting attachment event: %w", err)
	}

	if evt.RoomID != room || evt.ID != message {
		return "", errors.New("attachment event not allowed")
	}

	evt, err = b.parseEvent(ctx, evt)
	if err != nil {
		return "", err
	}

	msg := b.filterMessage(evt)
	if msg == nil || msg.MsgType == event.MsgText {
		return "", errors.New("event is not an allowed attachment")
	}

	return b.downloadAttachment(ctx, msg, dir)
}

// Unlike sync events, GetEvent responses haven't been parsed or decrypted.
func (b *Backend) parseEvent(ctx context.Context, evt *event.Event) (*event.Event, error) {
	if err := evt.Content.ParseRaw(evt.Type); err != nil {
		return nil, fmt.Errorf("parsing attachment event: %w", err)
	}

	if evt.Type == event.EventEncrypted {
		decrypted, err := b.cryptoHelper.Decrypt(ctx, evt)
		if err != nil {
			return nil, fmt.Errorf("decrypting attachment event: %w", err)
		}

		return decrypted, nil
	}

	return evt, nil
}
