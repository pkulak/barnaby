package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Source names for inbox items.
const (
	noReplyToken       = "NO_REPLY"
	sourceUser         = "user"
	sourceRoomContext  = "room_context"
	sourceTrigger      = "trigger"
	sourceCompact      = "compact"
	sourceVoice        = "voice"
	sourceVoiceCompact = "voice_compact"
	sourceMCP          = "mcp"
)

// Worker owns one Pi process and drains chat, background, voice, or MCP inbox items.
type Worker struct {
	inbox   *InboxStore
	piCfg   PiConfig
	startPi func(PiConfig, string, bool) (*PiProcess, error)
	app     *App
	matrix  workerMatrix

	roomID atomic.Value // string, resolved lazily from .room_id file

	background    bool
	voice         bool
	voiceService  *VoiceService
	mcpService    *MCPService
	mcpSessions   *mcpSessionStore // non-nil only for the MCP worker
	triggerPrompt string

	// progressScript summarizes a running chat turn for its status message.
	progressScript   string
	progressDelay    time.Duration
	progressInterval time.Duration

	// mu protects pi, lastUse, compactResult, currentCancel, currentItemID, freshStart, and turned.
	mu         sync.Mutex
	pi         *PiProcess
	freshStart bool // the next turn spawns without --continue
	// turned is set once a turn uses the current process. A process started
	// only to record room context is reaped without idle compaction.
	turned        bool
	lastUse       time.Time
	currentCancel context.CancelFunc
	currentItemID string
	compactResult chan compactOutcome

	// fallbackUntil keeps triggers on the fallback model after the primary
	// model fails. Only the worker goroutine uses it.
	fallbackUntil time.Time

	// wake is signalled (non-blocking) after new work is enqueued.
	wake chan struct{}
}

// compactOutcome carries the result of a compact operation back to the caller.
type compactOutcome struct {
	result *CompactResult
	err    error
}

type workerMatrix interface {
	SetTyping(ctx context.Context, conversationID string, typing bool)
	SendMessage(ctx context.Context, conversationID, text, replyToID string) string
	EditMessage(ctx context.Context, conversationID, eventID, text string) error
	RedactMessage(ctx context.Context, conversationID, eventID string) error
}

// NewWorker creates a chat worker. The Pi process starts lazily on first dequeue.
func NewWorker(inbox *InboxStore, piCfg PiConfig) *Worker {
	return newWorker(inbox, piCfg, "", false)
}

// NewBackgroundWorker creates a worker for trigger items.
func NewBackgroundWorker(inbox *InboxStore, piCfg PiConfig, triggerPrompt string) *Worker {
	return newWorker(inbox, piCfg, triggerPrompt, true)
}

// NewVoiceWorker creates a worker for HTTP voice turns.
func NewVoiceWorker(inbox *InboxStore, piCfg PiConfig) *Worker {
	worker := newWorker(inbox, piCfg, "", false)
	worker.voice = true

	return worker
}

// NewMCPWorker creates a worker for MCP requests.
func NewMCPWorker(inbox *InboxStore, piCfg PiConfig) *Worker {
	worker := newWorker(inbox, piCfg, "", false)
	worker.mcpSessions = newMCPSessionStore()

	return worker
}

func newWorker(inbox *InboxStore, piCfg PiConfig, triggerPrompt string, background bool) *Worker {
	return &Worker{
		inbox:            inbox,
		piCfg:            piCfg,
		startPi:          StartPi,
		triggerPrompt:    triggerPrompt,
		background:       background,
		lastUse:          time.Now(),
		wake:             make(chan struct{}, 1),
		progressDelay:    defaultProgressDelay,
		progressInterval: defaultProgressInterval,
	}
}

// SetApp wires the app reference (phase 2 of init).
func (w *Worker) SetApp(app *App) { w.app = app }

// SetMatrix wires the Matrix reference (phase 2 of init).
func (w *Worker) SetMatrix(matrixClient workerMatrix) { w.matrix = matrixClient }

// SetVoiceService wires completion routing for a voice worker.
func (w *Worker) SetVoiceService(service *VoiceService) { w.voiceService = service }

// SetProgressScript sets the script that summarizes chat turns for their
// status messages. Empty disables status messages.
func (w *Worker) SetProgressScript(script string) { w.progressScript = script }

// SetMCPService wires completion routing for an MCP worker.
func (w *Worker) SetMCPService(service *MCPService) { w.mcpService = service }

// Notify wakes the worker loop after an item is enqueued.
func (w *Worker) Notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run is the main worker loop. It blocks until ctx is cancelled.
func (w *Worker) Run(ctx context.Context) {
	slog.Info("worker: started")

	w.drainOnce(ctx)

	for {
		select {
		case <-ctx.Done():
			w.stopPi()
			slog.Info("worker: stopped")

			return
		case <-w.wake:
			w.drainOnce(ctx)
		}
	}
}

// Abort cancels the currently running operation, if any.
func (w *Worker) Abort() bool {
	w.mu.Lock()
	cancel := w.currentCancel
	w.mu.Unlock()

	if cancel != nil {
		cancel()

		return true
	}

	return false
}

// AbortItem cancels the current operation only if it belongs to requestID.
func (w *Worker) AbortItem(requestID string) {
	w.mu.Lock()
	cancel := w.currentCancel
	matches := cancel != nil && w.currentItemID == requestID
	w.mu.Unlock()

	if matches {
		cancel()
	}
}

// IsActive returns true if a pi process is alive.
func (w *Worker) IsActive() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.pi != nil && w.pi.IsAlive()
}

// Restart kills the current pi process and marks the next turn to
// start without --continue. Without the flag, the next turn would resume
// the same on-disk session (pi persists sessions as jsonl files that
// --continue picks up), so a user stuck at a 429 context-limit wall
// would restart straight back into it.
func (w *Worker) Restart(ctx context.Context) {
	if !w.background && !w.voice && w.mcpSessions == nil {
		if err := w.inbox.queries.ClearRoomHistory(ctx); err != nil {
			slog.Error("clearing room history", "error", err)
		}

		if _, err := w.inbox.queries.TakeChatRotation(ctx); err != nil {
			slog.Error("clearing chat rotation", "error", err)
		}
	}

	w.resetSession(ctx)
}

// Compact enqueues a compact operation and waits for the result.
func (w *Worker) Compact(ctx context.Context) (*CompactResult, error) {
	if !w.IsActive() {
		return nil, errors.New("no active session")
	}

	w.mu.Lock()
	if w.compactResult != nil {
		w.mu.Unlock()

		return nil, errors.New("compact already in progress")
	}

	ch := make(chan compactOutcome, 1)
	w.compactResult = ch
	w.mu.Unlock()

	source := sourceCompact
	if w.voice {
		source = sourceVoiceCompact
	}

	if err := w.inbox.Enqueue(ctx, PriorityUser, source, "", "", ""); err != nil {
		w.mu.Lock()
		w.compactResult = nil
		w.mu.Unlock()

		return nil, fmt.Errorf("enqueuing compact: %w", err)
	}

	w.Notify()

	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("compact cancelled: %w", ctx.Err())
	case outcome := <-ch:
		return outcome.result, outcome.err
	}
}

// SetRoomID sets the room ID for this worker.
func (w *Worker) SetRoomID(roomID string) {
	w.roomID.Store(roomID)
}

// SkillsSummary returns a formatted list of loaded skill paths.
func (w *Worker) SkillsSummary() string {
	skills := w.piCfg.Skills
	if len(skills) == 0 {
		return "No skills loaded."
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "%d skill(s) loaded:\n", len(skills))

	for _, s := range skills {
		fmt.Fprintf(&sb, "- %s\n", filepath.Base(s))
	}

	return sb.String()
}

// StartIdleReaper kills the pi process after the configured idle timeout.
func (w *Worker) StartIdleReaper(ctx context.Context) {
	if w.piCfg.IdleTimeout <= 0 && w.mcpSessions == nil {
		return
	}

	go func() {
		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				w.reapIfIdle(ctx)
			}
		}
	}()
}

func (w *Worker) resetSession(ctx context.Context) {
	w.mu.Lock()
	if w.piCfg.Ephemeral {
		defer w.mu.Unlock()

		if w.currentCancel != nil {
			w.currentCancel()
		}

		w.forget(ctx)

		return
	}

	w.freshStart = true
	cancel := w.currentCancel
	pi := w.pi
	w.pi = nil
	w.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	if pi != nil {
		slog.Info("worker: stopping Pi process for restart")
		pi.Kill()
	}
}

// compactIdleMinTokens is the context size below which compacting an idle
// session costs more than it saves. Compaction spends a summarization call to
// shrink a context that only matters if the session is resumed. A zero count
// means pi could not report usage, so this compacts anyway rather than skip.
const compactIdleMinTokens = 32_000

// compactIdleLimit caps how many times a session is summarized. Each summary
// is built from the previous one, so detail degrades with every pass. The
// reap that would make this compaction starts a fresh session instead.
const compactIdleLimit = 7

// reapIfIdle compacts and then stops an idle pi process. Compaction is
// opportunistic: a failure still reaps, and the idle condition is re-checked
// after compaction so a message that arrives mid-summary keeps the process up.
func (w *Worker) reapIfIdle(ctx context.Context) {
	if w.reapSessions() || !w.isIdle() {
		return
	}

	w.mu.Lock()
	turned := w.turned
	w.mu.Unlock()

	reset := false
	if w.piCfg.CompactOnIdle && turned {
		reset = w.compactIdleSession(ctx)

		// Room messages can keep the process busy past the re-check below.
		// Without a new turn, the next tick must not compact again.
		w.mu.Lock()
		w.turned = false
		w.mu.Unlock()
	}

	if !w.isIdle() {
		return
	}

	slog.Info("worker: reaping idle pi process", "fresh_session", reset)

	if reset {
		if !w.voice {
			if err := w.inbox.queries.MarkChatRotation(ctx); err != nil {
				slog.Error("marking chat rotation", "error", err)
			}
		}

		w.resetSession(ctx)

		return
	}

	w.stopPi()
}

func (w *Worker) isIdle() bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.currentCancel == nil && w.pi != nil && w.pi.IsAlive() && time.Since(w.lastUse) > w.piCfg.IdleTimeout
}

// compactIdleSession compacts an idle session, or returns true without
// compacting when the session has reached compactIdleLimit and should be
// replaced by a fresh one.
func (w *Worker) compactIdleSession(ctx context.Context) bool {
	w.mu.Lock()
	pi := w.pi
	w.mu.Unlock()

	if pi == nil || !pi.IsAlive() {
		return false
	}

	stats, err := pi.SessionStats(ctx)
	if err != nil {
		slog.Warn("worker: idle session stats failed", "error", err)

		return false
	}

	if stats.Tokens != 0 && stats.Tokens < compactIdleMinTokens {
		return false
	}

	compactions, err := countCompactions(stats.SessionFile)
	if err != nil {
		slog.Warn("worker: counting session compactions failed", "error", err)
	} else if compactions >= compactIdleLimit-1 {
		slog.Info("worker: idle session reached compaction limit", "compactions", compactions)

		return true
	}

	slog.Info("worker: compacting idle session", "tokens", stats.Tokens, "compactions", compactions)

	if _, err := w.Compact(ctx); err != nil {
		slog.Warn("worker: idle compaction failed", "error", err)
	}

	return false
}

// countCompactions counts the compaction entries in a pi session file.
func countCompactions(path string) (int, error) {
	if path == "" {
		return 0, errors.New("pi reported no session file")
	}

	f, err := os.Open(path)
	if err != nil {
		return 0, fmt.Errorf("opening session file: %w", err)
	}
	defer f.Close()

	count := 0

	dec := json.NewDecoder(f)

	for {
		var entry struct {
			Type string `json:"type"`
		}

		err := dec.Decode(&entry)
		if errors.Is(err, io.EOF) {
			return count, nil
		}

		if err != nil {
			return 0, fmt.Errorf("parsing %s: %w", path, err)
		}

		if entry.Type == "compaction" {
			count++
		}
	}
}

func (w *Worker) dequeue(ctx context.Context) (Inbox, error) {
	if w.background {
		return w.inbox.ClaimBackground(ctx)
	}

	if w.voice {
		return w.inbox.DequeueVoice(ctx)
	}

	if w.mcpSessions != nil {
		return w.inbox.DequeueMCP(ctx)
	}

	return w.inbox.DequeueChat(ctx)
}

func (w *Worker) drainOnce(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}

		item, err := w.dequeue(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return
		}

		if err != nil {
			if ctx.Err() == nil {
				slog.Error("worker: dequeue failed", "error", err)
			}

			return
		}

		if w.processItem(ctx, item) {
			return
		}
	}
}

// processItem handles one inbox item.
func (w *Worker) processItem(ctx context.Context, item Inbox) bool {
	slog.Info("worker: processing", "source", item.Source, "priority", item.Priority, "id", item.ID)

	itemCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	w.mu.Lock()
	w.currentCancel = cancel
	w.currentItemID = item.MessageID
	w.mu.Unlock()

	defer func() {
		w.mu.Lock()
		w.currentCancel = nil
		w.currentItemID = ""
		w.mu.Unlock()
	}()

	// A trigger row stays claimed in the inbox until its turn ends, so a crash
	// mid-turn leaves it for ResetClaimedTriggers to recover. Preserve the claim
	// only when the worker itself is shutting down; an explicit abort or restart
	// cancels itemCtx while the parent ctx remains live and should drop the task.
	if item.Source == sourceTrigger {
		defer func() {
			if ctx.Err() != nil {
				slog.Warn("worker: trigger left claimed during shutdown", "id", item.ID)

				return
			}

			if err := w.inbox.Complete(context.Background(), item.ID); err != nil { //nolint:contextcheck // completion must outlive turn cancellation
				slog.Error("worker: failed to complete trigger", "id", item.ID, "error", err)
			}
		}()
	}

	var stopDraining bool

	switch item.Source {
	case sourceCompact, sourceVoiceCompact:
		w.processCompact(itemCtx)
	case sourceVoice:
		w.processVoicePrompt(itemCtx, item)
	case sourceMCP:
		w.processMCPRequest(itemCtx, item)
	case sourceRoomContext:
		w.processRoomContext(itemCtx, item)
	default:
		stopDraining = w.processPrompt(itemCtx, item)
	}

	if itemCtx.Err() != nil {
		w.stopPi()
	}

	return stopDraining
}

// processPrompt handles a user or trigger item.
func (w *Worker) processPrompt(ctx context.Context, item Inbox) bool {
	prompt, ok := w.buildPrompt(item)
	if !ok {
		return false
	}

	convID := resolveConversationID(item.ConversationID, w.piCfg.DefaultRoomID, w.resolveRoomID())

	if convID == "" {
		return w.handleNoRoomID(item) //nolint:contextcheck // requeue uses context.Background intentionally
	}

	stopTyping := func(context.Context) {}
	if item.Source == sourceUser && !item.IsGroup {
		stopTyping = w.startTyping(ctx, convID)
	}
	defer stopTyping(context.Background()) //nolint:contextcheck // must clear typing after cancellation

	if item.Source == sourceTrigger {
		w.resetTriggerSession(ctx)
	}

	progress := w.startProgress(ctx, item, convID)
	// Errors and cancellations end here; finish ignores later calls.
	defer progress.finish(ctx, "Stopped")

	onEvent := w.eventHandler(ctx, item, convID, progress)

	pi, reply, err := w.sendTurn(ctx, item, prompt, onEvent)
	if err != nil {
		w.handlePiError(ctx, item, convID, "pi prompt failed", err, pi != nil)

		return false
	}

	w.mu.Lock()
	w.lastUse = time.Now()
	w.mu.Unlock()

	reply = w.prepareReply(ctx, pi, item, convID, reply, onEvent)

	if shouldSuppressReply(reply, item.Source, w.background) {
		progress.finish(ctx, "")

		return false
	}

	reply, targetRoom := extractSendTo(reply)
	if targetRoom != "" {
		targetRoom = w.app.resolveRoomID(ctx, targetRoom)
	}

	replyRoom, replyToID := replyDestination(convID, item.ConversationID, item.ReplyTo, targetRoom)

	if ctx.Err() != nil {
		slog.Info("worker: cancelled item dropped before reply", "source", item.Source)

		return false
	}

	progress.finish(ctx, progressDoneLabel(convID, replyRoom))
	w.app.sendReplyWithFiles(ctx, replyRoom, reply, replyToID, !w.background, w.background)

	return false
}

// sendTurn sends a user or trigger prompt. A failed trigger turn continues on
// the fallback model.
func (w *Worker) sendTurn(ctx context.Context, item Inbox, prompt string, onEvent func(rpcEvent)) (*PiProcess, string, error) {
	if item.Source == sourceUser {
		prompt = w.afterRotation(ctx, item, prompt)
	}

	pi, reply, err := w.sendWithRetry(ctx, prompt, onEvent)
	if err != nil && item.Source == sourceTrigger {
		reply, err = w.continueOnFallback(ctx, pi, err, onEvent)
	}

	return pi, reply, err
}

// processRoomContext records a room message in the chat session, retrying
// once with a fresh process. It doesn't update lastUse, so the idle timer
// still measures time since the last turn.
func (w *Worker) processRoomContext(ctx context.Context, item Inbox) {
	for range 2 {
		pi, err := w.ensurePiFor(ctx, false)
		if err == nil {
			err = pi.AppendContext(ctx, item.Content)
		}

		if err == nil {
			return
		}

		if ctx.Err() != nil {
			// Keep the message for the next run instead of losing it.
			if err := w.inbox.Restore(context.Background(), item); err != nil { //nolint:contextcheck // restore must outlive cancellation
				slog.Error("worker: failed to restore room message (item lost)", "error", err)
			}

			return
		}

		if errors.Is(err, errRoomContextNotHandled) {
			// Retrying would only start another model turn.
			slog.Error("worker: dropped room message", "conversation", item.ConversationID, "error", err)
			w.stopPi()

			return
		}

		slog.Warn("worker: recording room message failed", "error", err)
		w.stopPi()
	}

	slog.Error("worker: dropped room message", "conversation", item.ConversationID)
}

// resetTriggerSession discards any context left over from a previous
// background turn so each trigger starts clean. Pi stays alive — new_session
// only swaps the in-memory session, so no process restart and no latency. If
// the reset fails, stop the process so the next prompt spawns a fresh one
// instead of reusing stale context.
func (w *Worker) resetTriggerSession(ctx context.Context) {
	pi, err := w.ensurePi(ctx)
	if err == nil {
		err = pi.NewSession(ctx)
	}

	if err == nil {
		err = w.selectTriggerModel(ctx, pi)
	}

	if err != nil {
		if ctx.Err() != nil {
			return
		}

		slog.Warn("worker: failed to reset trigger session, restarting pi", "error", err)
		w.stopPi()
	}
}

// selectTriggerModel uses the fallback model during its cooldown and the
// primary model otherwise.
func (w *Worker) selectTriggerModel(ctx context.Context, pi *PiProcess) error {
	provider, model := w.piCfg.Provider, w.piCfg.Model
	if w.piCfg.FallbackModel != "" && time.Now().Before(w.fallbackUntil) {
		provider, model = w.piCfg.FallbackProvider, w.piCfg.FallbackModel
	}

	if cmp.Or(pi.model, w.piCfg.Provider+"/"+w.piCfg.Model) == provider+"/"+model {
		return nil
	}

	slog.Info("worker: switching background model", "provider", provider, "model", model)

	return pi.SetModel(ctx, provider, model)
}

// continueOnFallback finishes a trigger turn on the fallback model after the
// primary model fails with a provider error. The session keeps the earlier
// tool results, so the fallback picks up where the primary stopped. The
// fallback stays selected for FallbackCooldown.
func (w *Worker) continueOnFallback(ctx context.Context, pi *PiProcess, err error, onEvent func(rpcEvent)) (string, error) {
	fallback := w.piCfg.FallbackProvider + "/" + w.piCfg.FallbackModel

	var providerErr *providerError
	if w.piCfg.FallbackModel == "" || pi == nil || pi.model == fallback || !errors.As(err, &providerErr) {
		return "", err
	}

	w.fallbackUntil = time.Now().Add(w.piCfg.FallbackCooldown)
	slog.Warn("worker: background model failed, continuing on fallback",
		"fallback", fallback, "until", w.fallbackUntil.Format(time.RFC3339), "error", err)

	if errSet := pi.SetModel(ctx, w.piCfg.FallbackProvider, w.piCfg.FallbackModel); errSet != nil {
		return "", errors.Join(err, fmt.Errorf("switching to fallback model: %w", errSet))
	}

	return pi.sendAndWait(ctx, "Continue.", onEvent)
}

func (w *Worker) processVoicePrompt(ctx context.Context, item Inbox) {
	if w.voiceService == nil {
		slog.Error("voice worker has no completion service")

		return
	}

	deadline, ok := w.voiceService.begin(item.MessageID)
	if !ok {
		slog.Info("voice worker: skipping orphaned request", "request_id", item.MessageID)

		return
	}

	turnCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	pi, reply, err := w.sendWithRetry(turnCtx, injectTimestamp(item.Content, time.Now()), nil)
	if err != nil {
		w.handleVoicePiError(turnCtx, item.MessageID, pi, err)

		return
	}

	w.mu.Lock()
	w.lastUse = time.Now()
	w.mu.Unlock()

	reply = w.prepareVoiceReply(turnCtx, pi, reply)
	if shouldSuppressReply(reply, sourceVoice, false) {
		w.voiceService.complete(item.MessageID, VoiceResponse{Text: "", Delivery: deliveryVoice})

		return
	}

	result := w.app.deliverVoiceReply(turnCtx, w.piCfg.DefaultRoomID, reply)
	w.voiceService.complete(item.MessageID, result)
}

func (w *Worker) handleVoicePiError(ctx context.Context, requestID string, pi *PiProcess, err error) {
	if isContextCancellation(ctx, err) {
		w.stopPi()
		w.voiceService.completeError(requestID, voiceCancellationError(ctx))

		return
	}

	var providerErr *providerError
	if !errors.As(err, &providerErr) && pi != nil {
		w.stopPi()
	}

	slog.Error("voice worker: pi prompt failed", "request_id", requestID, "error", err)
	w.voiceService.completeError(requestID, &voiceError{
		Status:  http.StatusBadGateway,
		Code:    "agent_failed",
		Message: "Barnaby could not complete the request.",
	})
}

func voiceCancellationError(ctx context.Context) *voiceError {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &voiceError{Status: http.StatusGatewayTimeout, Code: "timeout", Message: "The voice turn took too long."}
	}

	return &voiceError{Status: http.StatusServiceUnavailable, Code: "turn_cancelled", Message: "The voice turn was cancelled."}
}

func (w *Worker) prepareVoiceReply(ctx context.Context, pi *PiProcess, reply string) string {
	reply, _ = extractReaction(reply)
	if reply == "" {
		reply = w.retryEmptyResponse(ctx, pi, nil)
		reply, _ = extractReaction(reply)
	}

	return reply
}

// prepareReply extracts and applies an optional Matrix reaction, and retries a
// genuinely empty user response. A reaction-only response is intentional
// output and must not trigger the empty-response summary prompt.
func (w *Worker) prepareReply(
	ctx context.Context,
	pi *PiProcess,
	item Inbox,
	convID, reply string,
	onEvent func(rpcEvent),
) string {
	reply, reaction := extractReaction(reply)
	if item.Source == sourceUser && reply == "" && reaction == nil {
		reply = w.retryEmptyResponse(ctx, pi, onEvent)
		reply, reaction = extractReaction(reply)
	}

	// Reactions always apply to the source conversation. A later <send-to>
	// tag may reroute the text reply, but never the reaction target.
	if item.Source == sourceUser && reaction != nil {
		w.app.sendReaction(ctx, convID, *reaction)
	}

	return reply
}

// startProgress starts status updates for a chat turn when a progress script
// is set, and returns nil otherwise.
func (w *Worker) startProgress(ctx context.Context, item Inbox, convID string) *progressReporter {
	if w.progressScript == "" || item.Source != sourceUser {
		return nil
	}

	return startProgressReporter(ctx, w.progressScript, w.matrix, convID, item.Content,
		w.progressDelay, w.progressInterval)
}

// eventHandler returns the Pi event callback for a turn. It feeds the
// progress reporter when there is one. Otherwise it acknowledges the first
// tool used for a Matrix group message with an eyes reaction.
func (w *Worker) eventHandler(ctx context.Context, item Inbox, convID string, progress *progressReporter) func(rpcEvent) {
	if progress != nil {
		return progress.record
	}

	if w.background || item.Source != sourceUser || !item.IsGroup || item.MessageID == "" {
		return nil
	}

	notificationCtx := context.WithoutCancel(ctx)
	acknowledged := false

	return func(evt rpcEvent) {
		if acknowledged || evt.Type != rpcTypeToolExecutionStart {
			return
		}

		acknowledged = true

		go func() {
			reactionCtx, cancel := context.WithTimeout(notificationCtx, 10*time.Second)
			defer cancel()

			w.app.sendReaction(reactionCtx, convID, reactionRequest{messageID: item.MessageID, emoji: "👀"})
		}()
	}
}

// startTyping starts the Matrix typing indicator without an artificial delay.
// The returned function waits for the start attempt and clears it if necessary.
func (w *Worker) startTyping(ctx context.Context, convID string) func(context.Context) {
	var (
		started bool
		once    sync.Once
	)

	stop := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)

		select {
		case <-stop:
			return
		case <-ctx.Done():
			return
		default:
		}

		w.matrix.SetTyping(ctx, convID, true)

		started = true
	}()

	return func(clearCtx context.Context) {
		once.Do(func() { close(stop) })
		<-done

		if started {
			w.matrix.SetTyping(clearCtx, convID, false)
		}
	}
}

// buildPrompt assembles the prompt for the given inbox item, injecting the current time.
func (w *Worker) buildPrompt(item Inbox) (string, bool) {
	var prompt string

	switch item.Source {
	case sourceUser:
		prompt = item.Content
	case sourceTrigger:
		prompt = buildTriggerPrompt(w.triggerPrompt, item.Content)
	default:
		return "", false
	}

	return injectTimestamp(prompt, time.Now()), true
}

// shouldSuppressReply returns true if the reply should not be forwarded.
//
// NO_REPLY is a control token meaning "stay silent this turn". Chat replies
// must be exactly the token: a chat turn may legitimately quote NO_REPLY in
// text or code, so only an exact match counts. Background (trigger) replies
// may carry surrounding output — models habitually prepend a status line — so
// the token counts on either the first or last line. A <send-to> tag is
// removed first, so the check sees only the text that would be sent.
func shouldSuppressReply(reply, source string, background bool) bool {
	reply, _ = extractSendTo(reply)
	if reply == "" {
		slog.Info(source + ": empty response, suppressing")

		return true
	}

	if reply == noReplyToken {
		slog.Info(source + ": NO_REPLY, suppressing")

		return true
	}

	if background {
		lines := strings.Split(reply, "\n")
		if strings.TrimSpace(lines[0]) == noReplyToken || strings.TrimSpace(lines[len(lines)-1]) == noReplyToken {
			slog.Info(source + ": NO_REPLY (background), suppressing")

			return true
		}
	}

	return false
}

// promptTimeFormat is ISO 8601 to the minute, with the UTC offset the agent
// needs to write reminder timestamps.
const promptTimeFormat = "2006-01-02T15:04Z07:00"

// injectTimestamp adds the current time to every prompt's frontmatter, so the
// agent knows it. A prompt without frontmatter gets one.
func injectTimestamp(prompt string, now time.Time) string {
	line := "time: " + now.Format(promptTimeFormat) + "\n"
	// Without TZ, Go may only know the system zone as "Local".
	if zone := now.Location().String(); zone != "Local" && zone != "" {
		line += "timezone: " + zone + "\n"
	}

	if rest, ok := strings.CutPrefix(prompt, "---\n"); ok {
		return "---\n" + line + rest
	}

	return "---\n" + line + "---\n" + prompt
}

// handleNoRoomID requeues triggers (room may appear later) and drops
// everything else. Returns true if the item was requeued, signalling
// drainOnce to stop looping and wait for the next Notify.
func (w *Worker) handleNoRoomID(item Inbox) bool {
	if item.Source == sourceTrigger {
		if err := w.inbox.Requeue(context.Background(), item); err != nil {
			slog.Error("worker: failed to requeue trigger (item lost)", "error", err)
		} else {
			slog.Info("worker: no room ID for trigger, requeued")
		}

		return true
	}

	slog.Error("worker: no room ID available, dropping item", "source", item.Source)

	return false
}

// handlePiError handles errors from ensurePi or sendAndWait. Cancelled items
// are dropped; terminal failures kill the process and notify chat users.
func (w *Worker) handlePiError(ctx context.Context, item Inbox, convID, label string, err error, killPi bool) {
	if isContextCancellation(ctx, err) {
		slog.Info("worker: cancelled item dropped", "source", item.Source)

		return
	}

	var providerErr *providerError
	if errors.As(err, &providerErr) {
		slog.Warn("worker: provider request failed", "source", item.Source, "error", err)

		if item.Source == sourceUser {
			w.matrix.SendMessage(ctx, convID, providerErr.userMessage(), item.ReplyTo)
		}

		return
	}

	slog.Error("worker: "+label, "source", item.Source, "error", err)

	if killPi {
		w.stopPi()
	}

	if item.Source == sourceUser {
		w.matrix.SendMessage(ctx, convID, fmt.Sprintf("Error: %v", err), "")
	}
}

func (w *Worker) processCompact(ctx context.Context) {
	w.mu.Lock()
	ch := w.compactResult
	w.compactResult = nil
	pi := w.pi
	w.mu.Unlock()

	if ch == nil {
		slog.Warn("worker: compact item but no result channel")

		return
	}

	if pi == nil || !pi.IsAlive() {
		ch <- compactOutcome{err: errors.New("no active session")}

		return
	}

	result, err := pi.Compact(ctx)
	ch <- compactOutcome{result: result, err: err}
}

func isContextCancellation(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		ctx.Err() != nil
}

// sendWithRetry sends a prompt to pi, retrying once with a fresh
// process if the first attempt fails due to a stale/crashed process.
func (w *Worker) sendWithRetry(
	ctx context.Context,
	prompt string,
	onEvent func(rpcEvent),
) (*PiProcess, string, error) {
	pi, err := w.ensurePi(ctx)
	if err != nil {
		return nil, "", err
	}

	reply, err := pi.sendAndWait(ctx, prompt, onEvent)
	if err == nil {
		return pi, reply, nil
	}

	var providerErr *providerError
	if ctx.Err() != nil || errors.As(err, &providerErr) {
		return pi, "", err
	}

	slog.Info("worker: pi exited, starting fresh process")
	w.stopPi()

	pi, err = w.ensurePi(ctx)
	if err != nil {
		return nil, "", err
	}

	reply, err = pi.sendAndWait(ctx, prompt, onEvent)

	return pi, reply, err
}

// ensurePi returns a running Pi process for a turn.
func (w *Worker) ensurePi(ctx context.Context) (*PiProcess, error) {
	return w.ensurePiFor(ctx, true)
}

// ensurePiFor returns a running Pi process. A pending fresh start waits for a
// turn: Pi doesn't write a session file until it has a user or assistant
// message, so room context recorded in a fresh session could be lost. Context
// goes to the previous session instead, and the next turn replaces that
// process with a fresh one.
func (w *Worker) ensurePiFor(ctx context.Context, turn bool) (*PiProcess, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if pi := w.livePi(turn); pi != nil {
		return pi, nil
	}

	if ctx.Err() != nil {
		return nil, fmt.Errorf("ensurePi cancelled: %w", ctx.Err())
	}

	fresh := w.freshStart && turn
	roomID := w.resolveRoomID()

	pi, err := w.startPi(w.piCfg, roomID, fresh)
	if err != nil {
		return nil, err
	}

	if ctx.Err() != nil {
		pi.Kill()

		return nil, fmt.Errorf("ensurePi cancelled: %w", ctx.Err())
	}

	w.pi = pi
	w.turned = turn

	if turn {
		w.freshStart = false
	}

	return pi, nil
}

// livePi returns the running process, unless a turn needs a fresh start and
// the process is still on the previous session; that one is stopped. The
// caller holds mu.
func (w *Worker) livePi(turn bool) *PiProcess {
	if w.pi == nil || !w.pi.IsAlive() {
		return nil
	}

	if turn && w.freshStart {
		w.pi.Kill()
		w.pi = nil

		return nil
	}

	w.turned = w.turned || turn

	return w.pi
}

func (w *Worker) stopPi() {
	w.mu.Lock()
	pi := w.pi
	w.pi = nil
	w.mu.Unlock()

	if pi != nil {
		slog.Info("worker: stopping pi process")
		pi.Kill()
	}
}

func replyDestination(currentRoom, sourceRoom, replyToID, targetRoom string) (string, string) {
	if targetRoom == "" {
		return currentRoom, replyToID
	}

	if targetRoom != sourceRoom {
		replyToID = ""
	}

	return targetRoom, replyToID
}

// resolveConversationID determines the conversation ID for routing a reply,
// using the first non-empty value from the priority chain:
//
//  1. item.ConversationID — set by the user message that created the inbox row
//  2. DefaultRoomID — BARNABY_MATRIX_ROOM_ID, a stable default for triggers
//  3. resolveRoomID() — last user conversation captured by SetRoomID
func resolveConversationID(itemConvID, defaultRoomID, activeRoomID string) string {
	if itemConvID != "" {
		return itemConvID
	}

	if defaultRoomID != "" {
		return defaultRoomID
	}

	return activeRoomID
}

func (w *Worker) resolveRoomID() string {
	if id, ok := w.roomID.Load().(string); ok && id != "" {
		return id
	}

	stateDir := w.piCfg.StateDir
	if stateDir == "" {
		stateDir = w.piCfg.SessionDir
	}

	path := filepath.Join(stateDir, ".room_id")

	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}

	id := strings.TrimSpace(string(data))
	w.roomID.Store(id)

	return id
}

func (w *Worker) retryEmptyResponse(ctx context.Context, pi *PiProcess, onEvent func(rpcEvent)) string {
	slog.Warn("worker: empty response, re-prompting for summary")

	reply, err := pi.sendAndWait(ctx, "You just completed a task but your response contained no text for the user. Please briefly summarize what you did or respond to the user's message.", onEvent)
	if err != nil {
		slog.Error("worker: re-prompt failed", "error", err)

		return "(I completed some actions but failed to generate a summary.)"
	}

	return cmp.Or(reply, "(empty response)")
}
