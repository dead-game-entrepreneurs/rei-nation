// Package presence is the Messenger presence directory shared by every title.
// Each title publishes a persona's status in that title; the others show it to
// friends who play elsewhere. See docs/services/presence.md.
package presence

import (
	"maps"
	"strings"
	"sync"
)

// Status is a persona's Messenger presence in one title. Fields holds the EA
// Messenger presence keys (SHOW, STAT, PROD, TITL and so on) as published.
type Status struct {
	Title   string
	Persona string
	Fields  map[string]string
	seq     uint64
}

// Hub records the latest status per persona and title. A nil *Hub is valid and
// holds nothing, so a title built without one keeps its presence to itself.
type Hub struct {
	mu       sync.Mutex
	seq      uint64
	statuses map[string]map[string]Status // lower(persona) -> title -> status
	watchers map[*watcher]struct{}
}

func New() *Hub {
	return &Hub{statuses: make(map[string]map[string]Status), watchers: make(map[*watcher]struct{})}
}

// Set publishes persona's status in title; nil fields mark it offline there.
// Watchers in other titles are told the persona changed. Set never calls out,
// so callers may hold their own locks.
func (h *Hub) Set(title, persona string, fields map[string]string) {
	if h == nil || persona == "" {
		return
	}
	key := strings.ToLower(persona)
	h.mu.Lock()
	defer h.mu.Unlock()
	byTitle := h.statuses[key]
	old, had := byTitle[title]
	if fields == nil && !had || fields != nil && had && old.Persona == persona && maps.Equal(old.Fields, fields) {
		return
	}
	if fields == nil {
		delete(byTitle, title)
		if len(byTitle) == 0 {
			delete(h.statuses, key)
		}
	} else {
		if byTitle == nil {
			byTitle = make(map[string]Status)
			h.statuses[key] = byTitle
		}
		h.seq++
		byTitle[title] = Status{Title: title, Persona: persona, Fields: maps.Clone(fields), seq: h.seq}
	}
	for w := range h.watchers {
		if w.title != title {
			w.notify(persona)
		}
	}
}

// Elsewhere is persona's most recently published status in any title other
// than title, and false when it is offline everywhere else.
func (h *Hub) Elsewhere(title, persona string) (Status, bool) {
	if h == nil {
		return Status{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var best Status
	for t, s := range h.statuses[strings.ToLower(persona)] {
		if t != title && s.seq > best.seq {
			best = s
		}
	}
	if best.seq == 0 {
		return Status{}, false
	}
	best.Fields = maps.Clone(best.Fields)
	return best, true
}

// Watch calls changed, on its own goroutine and in order, with each persona
// whose status another title publishes. Repeated changes to a persona that is
// still queued are coalesced. stop ends the watch and waits for a running call.
func (h *Hub) Watch(title string, changed func(persona string)) (stop func()) {
	if h == nil {
		return func() {}
	}
	w := &watcher{title: title, pending: make(map[string]struct{}), wake: make(chan struct{}, 1), done: make(chan struct{})}
	h.mu.Lock()
	h.watchers[w] = struct{}{}
	h.mu.Unlock()
	go w.run(changed)
	var once sync.Once
	return func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.watchers, w)
			h.mu.Unlock()
			close(w.wake)
			<-w.done
		})
	}
}

type watcher struct {
	title   string
	mu      sync.Mutex
	order   []string
	pending map[string]struct{}
	wake    chan struct{}
	done    chan struct{}
}

// notify queues persona. Callers hold the hub lock, which keeps it from
// racing with stop closing wake.
func (w *watcher) notify(persona string) {
	key := strings.ToLower(persona)
	w.mu.Lock()
	if _, queued := w.pending[key]; !queued {
		w.pending[key] = struct{}{}
		w.order = append(w.order, persona)
	}
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *watcher) run(changed func(string)) {
	defer close(w.done)
	for range w.wake {
		for {
			w.mu.Lock()
			if len(w.order) == 0 {
				w.mu.Unlock()
				break
			}
			persona := w.order[0]
			w.order = w.order[1:]
			delete(w.pending, strings.ToLower(persona))
			w.mu.Unlock()
			changed(persona)
		}
	}
}
