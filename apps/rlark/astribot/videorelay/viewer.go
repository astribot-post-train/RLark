package videorelay

import (
	"context"
	"sync"
	"time"
)

// maxAge is how old the oldest waiting frame may get before a viewer's queue is cut to its newest keyframe: a slow
// viewer sees fewer frames, not older ones.
const maxAge = 500 * time.Millisecond

type frame struct {
	key      bool
	queuedAt time.Time
	data     []byte
}

// viewer is what waits to be sent to one connection.
type viewer struct {
	end  context.CancelCauseFunc // ends the connection, for this reason
	more chan struct{}           // holds one token while something may be waiting

	mu     sync.Mutex
	header []byte // never dropped, and sent before any frame
	queue  []frame
	late   bool // frames were dropped: nothing more is of use before the next keyframe
}

func newViewer(end context.CancelCauseFunc) *viewer {
	return &viewer{end: end, more: make(chan struct{}, 1)}
}

func (v *viewer) signal() {
	select {
	case v.more <- struct{}{}:
	default:
	}
}

func (v *viewer) pushHeader(header []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.header = header
	v.signal()
}

func (v *viewer) push(data []byte, key bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.late && !key {
		return
	}
	v.late = false
	v.queue = append(v.queue, frame{key: key, queuedAt: time.Now(), data: data})
	if time.Since(v.queue[0].queuedAt) > maxAge {
		v.keepNewestKeyframe()
	}
	v.signal()
}

func (v *viewer) keepNewestKeyframe() {
	last := len(v.queue) - 1
	newest := last
	for newest >= 0 && !v.queue[newest].key {
		newest--
	}
	v.late = newest < last
	if newest < 0 {
		v.queue = nil
	} else {
		v.queue = v.queue[newest : newest+1]
	}
}

// take is the next message, nil when what waited was dropped meanwhile.
func (v *viewer) take() []byte {
	v.mu.Lock()
	defer v.mu.Unlock()
	message := v.header
	if message != nil {
		v.header = nil
	} else if len(v.queue) > 0 {
		message, v.queue = v.queue[0].data, v.queue[1:]
	}
	if len(v.queue) > 0 {
		v.signal()
	}
	return message
}

// send passes the viewer's messages on until its connection ends.
func (v *viewer) send(c *connection, limit *budget) {
	for {
		select {
		case <-c.ctx.Done():
			return
		case c.unanswered <- struct{}{}:
		}
		var message []byte
		for message == nil {
			select {
			case <-c.ctx.Done():
				return
			case <-v.more:
				message = limit.spend(v.take)
			}
		}
		if c.write(message) != nil {
			return
		}
	}
}

// budget is one rate shared by all it is given to, first come first served.
type budget struct {
	bytesPerSecond float64        // 0: no limit
	turn           chan time.Time // its one value is when the next message may go
}

func newBudget(bitsPerSecond float64) *budget {
	b := &budget{bytesPerSecond: bitsPerSecond / 8, turn: make(chan time.Time, 1)}
	b.turn <- time.Time{}
	return b
}

// spend waits for the caller's turn and only then takes its message, so that nobody waits holding an old frame.
func (b *budget) spend(take func() []byte) []byte {
	if b.bytesPerSecond == 0 {
		return take()
	}
	next := <-b.turn
	time.Sleep(time.Until(next))
	message := take()
	if now := time.Now(); next.Before(now) {
		next = now
	}
	b.turn <- next.Add(time.Duration(float64(len(message)) / b.bytesPerSecond * float64(time.Second)))
	return message
}
