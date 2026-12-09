package foreach

import (
	"context"
	"slices"
	"sync"
)

type callEntry[V any] struct {
	ready chan struct{}
	value V
	err   error
}

type callCache[V any] struct {
	mu      sync.Mutex
	entries map[string]*callEntry[V]
}

func (c *callCache[V]) get(key string, load func() (V, error)) (V, error) {
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string]*callEntry[V])
	}
	if entry, ok := c.entries[key]; ok {
		c.mu.Unlock()
		<-entry.ready
		return entry.value, entry.err
	}
	entry := new(callEntry[V]{ready: make(chan struct{})})
	c.entries[key] = entry
	c.mu.Unlock()

	entry.value, entry.err = load()
	close(entry.ready)
	return entry.value, entry.err
}

type observedAgentState struct {
	state string
	ok    bool
}

type cachedObserver struct {
	base        paneObserver
	processes   callCache[terminalProcess]
	statusLists callCache[[]programStatus]
	agents      callCache[observedAgentState]
	panes       callCache[map[string]worktreePanes]
}

func (c *cachedObserver) agentState(ctx context.Context, block string) (string, bool) {
	result, _ := c.agents.get(block, func() (observedAgentState, error) {
		state, ok := c.base.agentState(ctx, block)
		return observedAgentState{state: state, ok: ok}, nil
	})
	return result.state, result.ok
}

func (c *cachedObserver) process(ctx context.Context, block string, out *terminalProcess) error {
	value, err := c.processes.get(block, func() (terminalProcess, error) {
		var result terminalProcess
		err := c.base.process(ctx, block, &result)
		return result, err
	})
	if err != nil {
		return err
	}
	*out = value
	return nil
}

func (c *cachedObserver) statuses(ctx context.Context, block string) ([]programStatus, error) {
	records, err := c.statusLists.get(block, func() ([]programStatus, error) {
		return c.base.statuses(ctx, block)
	})
	if err != nil {
		return nil, err
	}
	return slices.Clone(records), nil
}

func (c *cachedObserver) worktreePanes(ctx context.Context) (map[string]worktreePanes, error) {
	return c.panes.get("", func() (map[string]worktreePanes, error) {
		return c.base.worktreePanes(ctx)
	})
}

func newCachedObserver(base paneObserver) *cachedObserver {
	return new(cachedObserver{base: base})
}
