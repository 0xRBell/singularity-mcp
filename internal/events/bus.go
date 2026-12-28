package events

import (
	"sync"

	"github.com/0xRBell/singularity-mcp/internal/domain"
)

type EventType string

const (
	TypeSessionUpdated      EventType = "session.updated"
	TypeRunUpdated          EventType = "run.updated"
	TypeRunEvent            EventType = "run.event"
	TypePermissionRequested EventType = "permission.requested"
	TypePermissionResolved  EventType = "permission.resolved"
)

type Message struct {
	Type      EventType `json:"type"`
	SessionID string    `json:"session_id,omitempty"`
	RunID     string    `json:"run_id,omitempty"`
	Payload   any       `json:"payload"`
}

// Bus is an in-process non-blocking fan-out pub/sub bus for SSE, get_run long-poll, and MCP notifications.
type Bus struct {
	mu          sync.RWMutex
	nextID      uint64
	subscribers map[uint64]chan Message
}

func NewBus() *Bus {
	return &Bus{
		subscribers: make(map[uint64]chan Message),
	}
}

func (b *Bus) Subscribe(buffer int) (<-chan Message, func()) {
	if buffer <= 0 {
		buffer = 64
	}
	ch := make(chan Message, buffer)
	b.mu.Lock()
	b.nextID++
	id := b.nextID
	b.subscribers[id] = ch
	b.mu.Unlock()

	unsubscribe := func() {
		b.mu.Lock()
		if existing, ok := b.subscribers[id]; ok {
			delete(b.subscribers, id)
			close(existing)
		}
		b.mu.Unlock()
	}
	return ch, unsubscribe
}

func (b *Bus) Publish(msg Message) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, ch := range b.subscribers {
		select {
		case ch <- msg:
		default:
			// Slow subscriber: drop rather than stall ACP stream.
		}
	}
}

func (b *Bus) PublishSessionUpdated(s domain.Session) {
	b.Publish(Message{
		Type:      TypeSessionUpdated,
		SessionID: s.ID,
		Payload:   s,
	})
}

func (b *Bus) PublishRunUpdated(r domain.Run) {
	b.Publish(Message{
		Type:      TypeRunUpdated,
		SessionID: r.SessionID,
		RunID:     r.ID,
		Payload:   r,
	})
}

func (b *Bus) PublishRunEvent(ev domain.RunEvent) {
	b.Publish(Message{
		Type:      TypeRunEvent,
		SessionID: ev.SessionID,
		RunID:     ev.RunID,
		Payload:   ev,
	})
}

func (b *Bus) PublishPermissionRequested(pr domain.PermissionRequest) {
	b.Publish(Message{
		Type:      TypePermissionRequested,
		SessionID: pr.SessionID,
		RunID:     pr.RunID,
		Payload:   pr,
	})
}

func (b *Bus) PublishPermissionResolved(pr domain.PermissionRequest) {
	b.Publish(Message{
		Type:      TypePermissionResolved,
		SessionID: pr.SessionID,
		RunID:     pr.RunID,
		Payload:   pr,
	})
}
