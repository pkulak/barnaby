package matrix

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type testAttachments struct {
	room  id.RoomID
	event id.EventID
}

func (a *testAttachments) SaveAttachment(_ context.Context, room id.RoomID, event id.EventID) (string, error) {
	a.room, a.event = room, event

	return "a7k3mf", nil
}

func (a *testAttachments) ResolveAttachment(_ context.Context, ref string) (id.RoomID, id.EventID, error) {
	if ref != "a7k3mf" {
		return "", "", errors.New("unknown reference")
	}

	return a.room, a.event, nil
}

func TestAttachmentWithoutStore(t *testing.T) {
	t.Parallel()

	msg := &event.MessageEventContent{MsgType: event.MsgImage, Body: "Our vacation", FileName: "beach.jpg"}

	got := (&Backend{}).attachmentText(t.Context(), &event.Event{}, msg)
	if got != "[attachment unavailable] Our vacation" {
		t.Errorf("attachment text = %q", got)
	}
}

func TestAttachmentOnDemand(t *testing.T) {
	t.Parallel()

	var downloads atomic.Int32

	server := attachmentServer(t, &downloads)
	defer server.Close()

	var received Message

	cfg := Config{
		Homeserver: server.URL, UserID: "@bot:test", SessionBaseDir: t.TempDir(),
		Attachments: &testAttachments{},
	}

	b, err := New(cfg, func(_ context.Context, msg Message) { received = msg })
	if err != nil {
		t.Fatal(err)
	}

	b.initialSynced.Store(true)
	b.roomStates["!room:test"] = &roomState{}
	b.handleMessage(t.Context(), &event.Event{
		RoomID: "!room:test", ID: "$photo", Sender: "@alice:test",
		Content: event.Content{Parsed: &event.MessageEventContent{
			MsgType: event.MsgImage, Body: "Our vacation", FileName: "beach.jpg", URL: "mxc://test/photo",
			Info: &event.FileInfo{MimeType: "image/jpeg", Size: 10},
		}},
	})

	const want = `[attachment id=a7k3mf name="beach.jpg" type="image/jpeg" bytes=10] Our vacation`

	if received.Text != want || downloads.Load() != 0 {
		t.Fatalf("received %q, downloads = %d", received.Text, downloads.Load())
	}

	checkAttachmentPermissions(t, b)

	path, stop := requestDownload(t, b)

	data, err := os.ReadFile(path)
	if err != nil || string(data) != "image data" || downloads.Load() != 1 {
		t.Fatalf("download = %q, err = %v, downloads = %d", data, err, downloads.Load())
	}

	if strings.HasPrefix(path, cfg.SessionBaseDir) || filepath.Ext(path) != ".jpg" {
		t.Fatalf("unexpected download path: %s", path)
	}

	stop()

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected shutdown to remove download, got %v", err)
	}
}

func attachmentServer(t *testing.T, downloads *atomic.Int32) *httptest.Server {
	t.Helper()

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/_matrix/client/v3/joined_rooms":
			_, _ = io.WriteString(w, `{"joined_rooms":["!room:test"]}`)
		case "/_matrix/client/v3/rooms/!room:test/event/$photo":
			_, _ = io.WriteString(w, `{"type":"m.room.message","room_id":"!room:test","event_id":"$photo",
				"sender":"@alice:test","content":{"msgtype":"m.image","filename":"beach.jpg",
				"body":"Our vacation","url":"mxc://test/photo"}}`)
		case "/_matrix/client/v1/media/download/test/photo":
			downloads.Add(1)

			_, _ = io.WriteString(w, "image data")
		case "/_matrix/client/v3/rooms/!room:test/receipt/m.read/$photo":
			_, _ = io.WriteString(w, "{}")
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
}

func checkAttachmentPermissions(t *testing.T, b *Backend) {
	t.Helper()

	dir := t.TempDir()
	if _, err := b.fetchAttachment(t.Context(), "!left:test", "$photo", dir); err == nil {
		t.Fatal("allowed download after leaving room")
	}

	b.allowedUsers = map[string]struct{}{"@bob:test": {}}
	if _, err := b.fetchAttachment(t.Context(), "!room:test", "$photo", dir); err == nil {
		t.Fatal("allowed download from blocked sender")
	}

	b.allowedUsers = nil
}

func requestDownload(t *testing.T, b *Backend) (string, func()) {
	t.Helper()

	stop, err := b.startDownloads(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	client := http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer

			return d.DialContext(ctx, "unix", filepath.Join(b.cfg.SessionBaseDir, "attachments.sock"))
		},
	}}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		"http://localhost/download?id=a7k3mf", nil)
	if err != nil {
		t.Fatal(err)
	}

	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("download: %s %s, %v", resp.Status, body, err)
	}

	return string(body), stop
}
