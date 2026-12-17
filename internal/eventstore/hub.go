package eventstore

import "sync"

// Hub fans out committed events to bounded per-stream subscribers. Publish
// never blocks: a subscriber whose buffer is full is marked overflowed and
// removed, so a slow consumer only disconnects itself.
type Hub struct {
	mu      sync.Mutex
	buffer  int
	streams map[string]map[*Subscriber]struct{}
	nextID  uint64
}

type Subscriber struct {
	hub      *Hub
	streamID string
	ch       chan Event
	overflow chan struct{}
	once     sync.Once
	removed  bool
}

func NewHub(bufferSize int) *Hub {
	if bufferSize <= 0 {
		bufferSize = 128
	}
	return &Hub{buffer: bufferSize, streams: map[string]map[*Subscriber]struct{}{}}
}

func (h *Hub) BufferSize() int { return h.buffer }

func (h *Hub) Subscribe(streamID string) *Subscriber {
	s := &Subscriber{
		hub:      h,
		streamID: streamID,
		ch:       make(chan Event, h.buffer),
		overflow: make(chan struct{}),
	}
	h.mu.Lock()
	subs := h.streams[streamID]
	if subs == nil {
		subs = map[*Subscriber]struct{}{}
		h.streams[streamID] = subs
	}
	subs[s] = struct{}{}
	h.nextID++
	h.mu.Unlock()
	return s
}

func (h *Hub) Unsubscribe(s *Subscriber) {
	if s == nil {
		return
	}
	h.mu.Lock()
	h.removeLocked(s)
	h.mu.Unlock()
}

func (h *Hub) removeLocked(s *Subscriber) {
	if s.removed {
		return
	}
	s.removed = true
	if subs := h.streams[s.streamID]; subs != nil {
		delete(subs, s)
		if len(subs) == 0 {
			delete(h.streams, s.streamID)
		}
	}
	s.once.Do(func() { close(s.overflow) })
}

// Publish enqueues ev for all subscribers of ev.StreamID. If a subscriber's
// buffer is full it is disconnected (overflow closed) without affecting the
// caller or other subscribers.
func (h *Hub) Publish(ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()
	subs := h.streams[ev.StreamID]
	for s := range subs {
		select {
		case s.ch <- ev:
		default:
			h.removeLocked(s)
		}
	}
}

func (s *Subscriber) Events() <-chan Event { return s.ch }

func (s *Subscriber) Overflowed() <-chan struct{} { return s.overflow }

// SubscriberCount reports the number of active subscribers for streamID.
func (h *Hub) SubscriberCount(streamID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.streams[streamID])
}
