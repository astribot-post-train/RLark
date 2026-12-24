package videorelay

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const (
	mostUnanswered = 5                // messages on the way: more would only fill the buffers between here and the viewer
	answerIn       = 10 * time.Second // a viewer that owes an answer and gives none for this long is gone
	closeIn        = 5 * time.Second
	longestReason  = 123 // bytes, all that a close message has room for
	codeNoPicture  = 4000 + http.StatusServiceUnavailable
)

// connection is one viewer's WebSocket. It ends with ctx, whose cause is what the viewer is told when that is a
// *websocket.CloseError.
type connection struct {
	socket     *websocket.Conn
	ctx        context.Context
	end        context.CancelCauseFunc
	left       chan struct{} // closed when nothing more can be read from the viewer
	unanswered chan struct{} // one for each message sent and not answered

	mu   sync.Mutex
	owed int // answers
}

// accept makes the request a connection, or refuses it and returns nil.
func accept(w http.ResponseWriter, q *http.Request, allowed func(*http.Request) bool) *connection {
	if !websocket.IsWebSocketUpgrade(q) {
		w.Header().Set("Upgrade", "websocket")
		http.Error(w, "this address is a WebSocket", http.StatusUpgradeRequired)
		return nil
	}
	socket, err := (&websocket.Upgrader{CheckOrigin: allowed}).Upgrade(w, q, nil)
	if err != nil {
		return nil // Upgrade has answered
	}
	socket.SetReadLimit(longestReason + 2) // answers are empty and a close message is this long at most
	ctx, end := context.WithCancelCause(context.Background())
	c := &connection{socket: socket, ctx: ctx, end: end, left: make(chan struct{}), unanswered: make(chan struct{}, mostUnanswered)}
	go c.readAnswers()
	return c
}

func sameHost(q *http.Request) bool {
	origin, err := url.Parse(q.Header.Get("Origin"))
	return err == nil && origin.Hostname() != "" && origin.Hostname() == (&url.URL{Host: q.Host}).Hostname()
}

func (c *connection) readAnswers() {
	defer close(c.left)
	defer c.end(nil)
	for {
		if _, _, err := c.socket.ReadMessage(); err != nil {
			c.socket.Close() // also frees a write to a viewer that takes nothing
			return
		}
		select {
		case <-c.unanswered:
			c.owe(-1)
		default:
		}
	}
}

func (c *connection) write(message []byte) error {
	c.owe(1)
	return c.socket.WriteMessage(websocket.BinaryMessage, message)
}

// owe counts the answers a viewer owes and gives it answerIn from the first of them, or from its latest answer.
func (c *connection) owe(change int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.owed += change
	if c.owed == 0 {
		c.socket.SetReadDeadline(time.Time{})
	} else if change < 0 || c.owed == 1 {
		c.socket.SetReadDeadline(time.Now().Add(answerIn))
	}
}

// finish closes the connection, telling a viewer that is still there why.
func (c *connection) finish() {
	defer c.socket.Close()
	c.end(nil)
	var why *websocket.CloseError
	if errors.As(context.Cause(c.ctx), &why) {
		c.socket.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(why.Code, why.Text), time.Now().Add(closeIn))
		select {
		case <-c.left: // it has answered the close message
		case <-time.After(closeIn):
		}
	}
}
