package server

import (
	"sync"
	"time"
)

// Event is pushed to dashboard clients over SSE.
type Event struct {
	Type   string    `json:"type"`
	At     time.Time `json:"at"`
	Target string    `json:"target,omitempty"`
	Actor  string    `json:"actor,omitempty"`
}

const maxSubscribers = 256

// Broker fans out events to SSE subscribers without blocking publishers.
type Broker struct {
	mu     sync.Mutex
	nextID int
	subs   map[int]chan Event
}

func newBroker() *Broker {
	return &Broker{subs: map[int]chan Event{}}
}

// Subscribe registers a subscriber. It returns a channel and an unsubscribe
// function. ok is false when the subscriber limit is reached.
func (b *Broker) Subscribe() (ch <-chan Event, cancel func(), ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.subs) >= maxSubscribers {
		return nil, func() {}, false
	}
	id := b.nextID
	b.nextID++
	c := make(chan Event, 32)
	b.subs[id] = c
	var once sync.Once
	cancel = func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, id)
			b.mu.Unlock()
		})
	}
	return c, cancel, true
}

// Publish sends an event to every subscriber. Slow subscribers drop events.
func (b *Broker) Publish(ev Event) {
	if ev.At.IsZero() {
		ev.At = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, c := range b.subs {
		select {
		case c <- ev:
		default:
		}
	}
}

// Subscribers returns the number of connected subscribers.
func (b *Broker) Subscribers() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.subs)
}
