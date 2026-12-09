package manager

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/VolkovDani/models-configurator/internal/history"
)

const maxWaiting = 128

var (
	errQueueFull     = errors.New("inference queue is full")
	errGroupConflict = errors.New("request group is pinned to another model profile")
)

type waiter struct {
	socket          string
	ready           chan struct{}
	modelID         string
	queued, started time.Time
	info            requestInfo
}

type dispatcher struct {
	record       func(history.Call)
	mu           sync.Mutex
	maxParallel  int
	running      []*waiter
	busySockets  map[string]bool
	waiting      []*waiter
	groups       map[string]binding
	priorities   map[string]int
	settingsMu   sync.Mutex
	priorityPath string
	samples      []sample
	next         int
}

func newDispatcher(maxParallel int) *dispatcher {
	return &dispatcher{
		maxParallel: maxParallel,
		busySockets: make(map[string]bool),
		groups:      make(map[string]binding),
		priorities:  maps.Clone(defaultPriorities),
	}
}

type binding struct {
	model   string
	touched time.Time
	active  int
}

// Keep pins between batches, including gaps for retries. Never evict a live
// group to admit a different one. The client also retains the full profile ID.
func (d *dispatcher) pin(w *waiter) error {
	key := w.info.Group
	if key == "" {
		return nil
	}
	b, ok := d.groups[key]
	if ok && b.active == 0 && w.queued.Sub(b.touched) >= time.Hour {
		delete(d.groups, key)
		ok = false
	}
	if ok && b.model != w.modelID {
		return errGroupConflict
	}
	if !ok && len(d.groups) >= 16384 {
		for id, g := range d.groups {
			if g.active == 0 && w.queued.Sub(g.touched) >= time.Hour {
				delete(d.groups, id)
			}
		}
		if len(d.groups) >= 16384 {
			return errQueueFull
		}
	}
	d.groups[key] = binding{w.modelID, w.queued, b.active + 1}
	return nil
}

func (d *dispatcher) unpin(w *waiter) {
	if key := w.info.Group; key != "" {
		b := d.groups[key]
		b.active--
		b.touched = time.Now()
		d.groups[key] = b
	}
}

// A point per second lets old background work catch up within the wait
// budget. Priority 100 remains reserved for embeddings.
func (w *waiter) score(now time.Time) int {
	if w.info.Priority == 100 {
		return 100
	}
	return min(99, w.info.Priority+int(now.Sub(w.queued)/time.Second))
}

func (d *dispatcher) admit(ctx context.Context, w *waiter) error {
	d.mu.Lock()
	if err := ctx.Err(); err != nil {
		d.mu.Unlock()
		return err
	}
	w.queued = time.Now()
	if w.info.Priority == 0 {
		w.info.Priority = d.priorities[w.info.Category]
	}
	immediate := len(d.running) < d.maxParallel && !d.busySockets[w.socket]
	if !immediate {
		limit := maxWaiting
		switch {
		case w.info.Priority < 80:
			limit -= 8
		case w.info.Priority < 100:
			limit -= 2
		}
		if len(d.waiting) >= limit {
			d.mu.Unlock()
			return errQueueFull
		}
	}
	if err := d.pin(w); err != nil {
		d.mu.Unlock()
		return err
	}
	if immediate {
		d.reserve(w)
		d.mu.Unlock()
		return nil
	}
	w.ready = make(chan struct{})
	d.waiting = append(d.waiting, w)
	d.mu.Unlock()
	select {
	case <-w.ready:
	case <-ctx.Done():
	}
	if err := ctx.Err(); err != nil {
		d.mu.Lock()
		if i := slices.Index(d.waiting, w); i >= 0 {
			d.waiting = slices.Delete(d.waiting, i, i+1)
			d.unpin(w)
		} else {
			d.finishLocked(w)
		}
		d.mu.Unlock()
		return err
	}
	return nil
}

func (d *dispatcher) reserve(w *waiter) {
	w.started = time.Now()
	w.info.Priority = w.score(w.started)
	d.running = append(d.running, w)
	if w.socket != "" {
		d.busySockets[w.socket] = true
	}
}

func (d *dispatcher) finish(w *waiter) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.finishLocked(w)
}

func (d *dispatcher) finishLocked(w *waiter) {
	i := slices.Index(d.running, w)
	d.running = slices.Delete(d.running, i, i+1)
	delete(d.busySockets, w.socket)
	d.unpin(w)
	// A bounded scan preserves FIFO ties and skips unavailable sockets.
	now := time.Now()
	best, score := -1, -1
	for i, next := range d.waiting {
		if !d.busySockets[next.socket] && next.score(now) > score {
			best, score = i, next.score(now)
		}
	}
	if best >= 0 {
		next := d.waiting[best]
		d.waiting = slices.Delete(d.waiting, best, best+1)
		d.reserve(next)
		close(next.ready)
	}
}
