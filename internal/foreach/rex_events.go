package foreach

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const rexReconnectDelay = 500 * time.Millisecond

type rexEventOutcome int

const (
	eventNoChange rexEventOutcome = iota
	eventChanged
	eventNeedResync
	eventSessionDestroyed
)

type rexEventEnvelope struct {
	Type    string         `json:"type"`
	Payload jsontext.Value `json:"payload"`
}

type rexSessionEventPayload struct {
	SessionID string           `json:"session_id"`
	Event     rexEventEnvelope `json:"event"`
}

type rexSessionDestroyedPayload struct {
	SessionID string `json:"session_id"`
}

type rexViewChangedPayload struct {
	Revision int `json:"revision"`
}

type rexBlockClosedPayload struct {
	BlockID string `json:"block_id"`
}

type rexBlockEventPayload struct {
	BlockID string         `json:"block_id"`
	Creator string         `json:"creator_name"`
	Name    string         `json:"name"`
	Payload jsontext.Value `json:"payload"`
}

type rexProgramStatusChangedPayload struct {
	ID     string        `json:"id"`
	Record programStatus `json:"record"`
}

type rexProgramStatusRemovedPayload struct {
	IDs []string `json:"ids"`
}

type rexChildExitedPayload struct {
	ExitCode int    `json:"exit_code"`
	Error    string `json:"error"`
}

type rexWatchUpdate struct {
	snapshot *rexSnapshot
	session  string
	legacy   map[string]string
	syncSeq  uint64
	err      error
}

type rexEventStream struct {
	cancel context.CancelFunc
	events <-chan rexEventEnvelope
	done   <-chan struct{}
	err    error
}

func (s *rexEventStream) close() {
	s.cancel()
	<-s.done
}

func (s *rexEventStream) waitErr() error {
	<-s.done
	return s.err
}

type rexWatcher struct {
	run            batchRun
	label          string
	reconnectDelay time.Duration
	notify         chan struct{}
	resync         chan struct{}
	done           chan struct{}
	mu             sync.Mutex
	sessionID      string
	legacy         bool
	legacyAgents   map[string]string
	requestedSeq   uint64
	completedSeq   uint64
	latest         rexWatchUpdate
}

func (w *rexWatcher) clearSession() {
	w.mu.Lock()
	w.sessionID = ""
	w.legacy = false
	w.legacyAgents = nil
	w.mu.Unlock()
}

func (w *rexWatcher) current() rexWatchUpdate {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.latest
}

func (w *rexWatcher) currentRequestedSeq() uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.requestedSeq
}

func (w *rexWatcher) discoverSession(ctx context.Context) bool {
	session, err := locateBatchSession(ctx, w.run, w.label, "")
	if err != nil {
		if ctx.Err() == nil {
			w.publish(rexWatchUpdate{err: err})
		}
		return false
	}
	if session.id == "" {
		return false
	}
	w.mu.Lock()
	w.sessionID = session.id
	w.legacy = session.legacy
	w.legacyAgents = maps.Clone(session.agents)
	w.mu.Unlock()
	return true
}

func (w *rexWatcher) handleSessionEvent(ctx context.Context, sessionID string, state *rexSnapshot, stream *rexEventStream, ev rexEventEnvelope) (*rexSnapshot, bool) {
	switch applyRexEvent(state, ev) {
	case eventChanged:
		w.publishSnapshot(state, 0)
		return state, true
	case eventNeedResync:
		return w.refreshSession(ctx, sessionID, stream)
	case eventSessionDestroyed:
		w.clearSession()
		w.publishSnapshot(newEmptyRexSnapshot(""), 0)
		return nil, false
	default:
		return state, true
	}
}

func (w *rexWatcher) handleStreamClose(ctx context.Context, stream *rexEventStream) {
	err := stream.waitErr()
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		w.publish(rexWatchUpdate{err: err})
	}
	w.waitReconnect(ctx)
}

func (w *rexWatcher) hydrateSession(ctx context.Context, sessionID string) (*rexSnapshot, error) {
	sessionRun := w.run
	sessionRun.session = sessionID
	return fetchRexSnapshot(ctx, sessionRun)
}

func (w *rexWatcher) loop(ctx context.Context) {
	defer close(w.done)
	for ctx.Err() == nil {
		sessionID := w.sessionTarget()
		if sessionID == "" {
			w.stepNoSession(ctx)
			continue
		}
		w.stepSession(ctx, sessionID)
	}
}

func (w *rexWatcher) needsResync() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.requestedSeq > w.completedSeq
}

func (w *rexWatcher) publish(update rexWatchUpdate) {
	w.mu.Lock()
	w.latest = update
	w.mu.Unlock()
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

func (w *rexWatcher) publishSnapshot(snapshot *rexSnapshot, seq uint64) {
	w.mu.Lock()
	if seq > w.completedSeq {
		w.completedSeq = seq
	}
	completed := w.completedSeq
	sessionID := w.sessionID
	legacy := w.legacy
	agents := maps.Clone(w.legacyAgents)
	w.mu.Unlock()
	publishedSession := sessionID
	if legacy {
		publishedSession = ""
	}
	w.publish(rexWatchUpdate{
		snapshot: snapshot.clone(),
		session:  publishedSession,
		legacy:   agents,
		syncSeq:  completed,
	})
}

func (w *rexWatcher) refreshSession(ctx context.Context, sessionID string, stream *rexEventStream) (*rexSnapshot, bool) {
	seq := w.currentRequestedSeq()
	next, err := w.hydrateSession(ctx, sessionID)
	if err != nil {
		if ctx.Err() == nil {
			w.publish(rexWatchUpdate{err: err})
		}
		return nil, false
	}
	outcome := drainRexEvents(next, stream.events)
	if outcome == eventSessionDestroyed {
		w.clearSession()
		w.publishSnapshot(newEmptyRexSnapshot(""), seq)
		return nil, false
	}
	if outcome == eventNeedResync {
		seq = w.currentRequestedSeq()
		refreshed, err := w.hydrateSession(ctx, sessionID)
		if err != nil {
			if ctx.Err() == nil {
				w.publish(rexWatchUpdate{err: err})
			}
			return nil, false
		}
		next = refreshed
	}
	w.publishSnapshot(next, seq)
	return next, true
}

func (w *rexWatcher) resyncIfSameSession(ctx context.Context, sessionID string, stream *rexEventStream) (*rexSnapshot, bool) {
	if w.sessionTarget() != sessionID {
		return nil, false
	}
	next, ok := w.refreshSession(ctx, sessionID, stream)
	if !ok {
		w.waitReconnect(ctx)
		return nil, false
	}
	return next, true
}

func (w *rexWatcher) sessionTarget() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sessionID
}

func (w *rexWatcher) signalResync() {
	select {
	case w.resync <- struct{}{}:
	default:
	}
}

func (w *rexWatcher) stepNoSession(ctx context.Context) {
	stream, err := startRexEventStream(ctx, w.run, "")
	if err != nil {
		if ctx.Err() == nil {
			w.publish(rexWatchUpdate{err: err})
			w.waitReconnect(ctx)
		}
		return
	}
	defer stream.close()
	if w.discoverSession(ctx) {
		return
	}
	w.publishSnapshot(newEmptyRexSnapshot(""), w.currentRequestedSeq())
	w.waitNoSession(ctx, stream)
}

func (w *rexWatcher) stepSession(ctx context.Context, sessionID string) {
	stream, err := startRexEventStream(ctx, w.run, sessionID)
	if err != nil {
		if ctx.Err() == nil {
			w.publish(rexWatchUpdate{err: err})
			w.waitReconnect(ctx)
		}
		return
	}
	defer stream.close()
	state, ok := w.refreshSession(ctx, sessionID, stream)
	if !ok {
		w.waitReconnect(ctx)
		return
	}
	w.waitSession(ctx, sessionID, state, stream)
}

func (w *rexWatcher) syncSession(sessionID string) uint64 {
	w.mu.Lock()
	if sessionID != "" {
		w.sessionID = sessionID
		w.legacy = false
		w.legacyAgents = nil
	}
	w.requestedSeq++
	seq := w.requestedSeq
	w.mu.Unlock()
	w.signalResync()
	return seq
}

func (w *rexWatcher) updates() <-chan struct{} {
	return w.notify
}

func (w *rexWatcher) wait() {
	<-w.done
}

func (w *rexWatcher) waitNoSession(ctx context.Context, stream *rexEventStream) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.resync:
			if w.sessionTarget() != "" || w.discoverSession(ctx) {
				return
			}
		case ev, ok := <-stream.events:
			if !ok {
				w.handleStreamClose(ctx, stream)
				return
			}
			if ev.Type == "session_created" && w.discoverSession(ctx) {
				return
			}
		}
	}
}

func (w *rexWatcher) waitReconnect(ctx context.Context) {
	delay := cmp.Or(w.reconnectDelay, rexReconnectDelay)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-w.resync:
	case <-timer.C:
	}
}

func (w *rexWatcher) waitSession(ctx context.Context, sessionID string, state *rexSnapshot, stream *rexEventStream) {
	for {
		if w.needsResync() {
			next, ok := w.resyncIfSameSession(ctx, sessionID, stream)
			if !ok {
				return
			}
			state = next
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-w.resync:
			next, ok := w.resyncIfSameSession(ctx, sessionID, stream)
			if !ok {
				return
			}
			state = next
		case ev, ok := <-stream.events:
			if !ok {
				w.handleStreamClose(ctx, stream)
				return
			}
			next, ok := w.handleSessionEvent(ctx, sessionID, state, stream, ev)
			if !ok {
				return
			}
			state = next
		}
	}
}

func startRexWatcher(ctx context.Context, run batchRun, label string) *rexWatcher {
	watcher := new(rexWatcher{
		run:            run,
		label:          label,
		reconnectDelay: rexReconnectDelay,
		notify:         make(chan struct{}, 1),
		resync:         make(chan struct{}, 1),
		done:           make(chan struct{}),
		sessionID:      run.session,
	})
	go watcher.loop(ctx)
	return watcher
}

func startRexEventStream(ctx context.Context, run batchRun, sessionID string) (*rexEventStream, error) {
	streamCtx, cancel := context.WithCancel(ctx)
	args := []string{"events", "--autostart=false", "--json"}
	if sessionID != "" {
		args = append(args, "-s", sessionID)
	}
	cmd := run.command(streamCtx, "rex", args...)
	cmd.Cancel = func() error {
		return cmd.Process.Signal(syscall.SIGTERM)
	}
	cmd.WaitDelay = 2 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, fmt.Errorf("rex events stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("start rex events: %w", err)
	}
	events := make(chan rexEventEnvelope, 64)
	done := make(chan struct{})
	stream := new(rexEventStream{cancel: cancel, events: events, done: done})
	go readRexEventStream(streamCtx, stdout, cmd, &stderr, events, stream, done)
	return stream, nil
}

func readRexEventStream(ctx context.Context, stdout io.ReadCloser, cmd *exec.Cmd, stderr *bytes.Buffer, events chan<- rexEventEnvelope, stream *rexEventStream, done chan<- struct{}) {
	defer close(done)
	defer close(events)
	reader := bufio.NewReader(stdout)
	for {
		line, err := reader.ReadBytes('\n')
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			var envelope rexEventEnvelope
			if json.Unmarshal(trimmed, &envelope) == nil {
				select {
				case events <- envelope:
				case <-ctx.Done():
					_ = stdout.Close()
					_ = cmd.Wait()
					return
				}
			}
		}
		if err != nil {
			break
		}
	}
	_ = stdout.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return
	}
	if waitErr != nil {
		stream.err = fmt.Errorf("rex events: %w %s", waitErr, strings.TrimSpace(stderr.String()))
	}
}

func drainRexEvents(state *rexSnapshot, events <-chan rexEventEnvelope) rexEventOutcome {
	outcome := eventNoChange
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return outcome
			}
			next := applyRexEvent(state, ev)
			if next == eventSessionDestroyed {
				return eventSessionDestroyed
			}
			if next > outcome {
				outcome = next
			}
		default:
			return outcome
		}
	}
}

func applyRexEvent(state *rexSnapshot, ev rexEventEnvelope) rexEventOutcome {
	if state == nil {
		return eventNeedResync
	}
	switch ev.Type {
	case "session_destroyed":
		return applySessionDestroyed(state, ev.Payload)
	case "session_event":
		return applySessionEvent(state, ev.Payload)
	default:
		return eventNoChange
	}
}

func isOtherSession(eventSession, currentSession string) bool {
	if eventSession == "" {
		return false
	}
	return eventSession != currentSession
}

func applySessionDestroyed(state *rexSnapshot, raw jsontext.Value) rexEventOutcome {
	var payload rexSessionDestroyedPayload
	if json.Unmarshal(raw, &payload) != nil {
		return eventNoChange
	}
	if isOtherSession(payload.SessionID, state.sessionID) {
		return eventNoChange
	}
	return eventSessionDestroyed
}

func applySessionEvent(state *rexSnapshot, raw jsontext.Value) rexEventOutcome {
	var payload rexSessionEventPayload
	if json.Unmarshal(raw, &payload) != nil {
		return eventNoChange
	}
	if isOtherSession(payload.SessionID, state.sessionID) {
		return eventNoChange
	}
	switch payload.Event.Type {
	case "session_destroyed":
		return eventSessionDestroyed
	case "session_view_changed":
		return applyViewChanged(state, payload.Event.Payload)
	case "block_closed":
		return applyBlockClosed(state, payload.Event.Payload)
	case "block_event":
		return applyRexBlockEvent(state, payload.Event.Payload)
	default:
		return eventNoChange
	}
}

func applyViewChanged(state *rexSnapshot, raw jsontext.Value) rexEventOutcome {
	var view rexViewChangedPayload
	if json.Unmarshal(raw, &view) != nil {
		return eventNeedResync
	}
	if view.Revision > state.revision {
		return eventNeedResync
	}
	return eventNoChange
}

func applyBlockClosed(state *rexSnapshot, raw jsontext.Value) rexEventOutcome {
	var closed rexBlockClosedPayload
	if json.Unmarshal(raw, &closed) != nil {
		return eventNoChange
	}
	if _, ok := state.blocks[closed.BlockID]; ok {
		delete(state.blocks, closed.BlockID)
		return eventChanged
	}
	return eventNoChange
}

func applyRexBlockEvent(state *rexSnapshot, raw jsontext.Value) rexEventOutcome {
	var payload rexBlockEventPayload
	if json.Unmarshal(raw, &payload) != nil {
		return eventNoChange
	}
	if payload.Creator != "com.superlogical.terminal" {
		return eventNoChange
	}
	block := state.blocks[payload.BlockID]
	if block == nil {
		return eventNeedResync
	}
	switch payload.Name {
	case "program_status_changed":
		return applyProgramStatusChanged(block, payload.Payload)
	case "program_status_removed":
		return applyProgramStatusRemoved(block, payload.Payload)
	case "child_exited":
		return applyChildExited(block, payload.Payload)
	default:
		return eventNoChange
	}
}

func applyProgramStatusChanged(block *rexBlockState, raw jsontext.Value) rexEventOutcome {
	var payload rexProgramStatusChangedPayload
	if json.Unmarshal(raw, &payload) != nil {
		return eventNoChange
	}
	record := payload.Record
	record.ID = cmp.Or(record.ID, payload.ID)
	if block.statuses == nil {
		block.statuses = make(map[string]programStatus)
	}
	if existing, ok := block.statuses[record.ID]; ok {
		if record.Updated.Before(existing.Updated) {
			return eventNoChange
		}
	}
	block.statuses[record.ID] = record
	block.statusErr = nil
	return eventChanged
}

func applyProgramStatusRemoved(block *rexBlockState, raw jsontext.Value) rexEventOutcome {
	var payload rexProgramStatusRemovedPayload
	if json.Unmarshal(raw, &payload) != nil {
		return eventNoChange
	}
	var changed bool
	for _, id := range payload.IDs {
		if _, ok := block.statuses[id]; ok {
			delete(block.statuses, id)
			changed = true
		}
	}
	if changed {
		return eventChanged
	}
	return eventNoChange
}

func applyChildExited(block *rexBlockState, raw jsontext.Value) rexEventOutcome {
	var payload rexChildExitedPayload
	if json.Unmarshal(raw, &payload) != nil {
		return eventNoChange
	}
	block.process.LastExit = new(terminalExit{Code: payload.ExitCode, Error: payload.Error})
	block.process.Child = nil
	block.process.Foreground = nil
	block.processErr = nil
	return eventChanged
}
