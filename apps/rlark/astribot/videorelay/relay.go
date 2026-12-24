// Package videorelay passes the robots' H.264 video on to browsers: each watched stream is read once, from the robot or
// from the relay above this one, and sent to every viewer over a WebSocket, one frame of fragmented MP4 a message
// (astribot/docs/camera/relay-design.zh-CN.md).
package videorelay

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	rlarklog "github.com/rlinf/rlark/apps/rlark/pkg/log"
)

const (
	askEvery  = 10 * time.Second
	askWithin = 5 * time.Second
)

// Config is where a relay reads and whom it serves.
type Config struct {
	Upstream    string  // the relay above, ws://address:port; empty: the robots themselves
	Reader      string  // the address of the relay that may read /stream/ here; empty: none
	ViewerRate  float64 // bits a second for all viewers together; 0: no limit
	FleetOrigin string  // answers whether a viewer may watch a /fleet/ address
	RLarkOrigin string  // the same for /rlark/
}

type relay struct {
	Config
	transport *http.Transport
	viewers   *budget

	mu      sync.Mutex
	streams map[string]*stream
}

func newRelay(config Config) *relay {
	return &relay{Config: config, transport: &http.Transport{MaxIdleConnsPerHost: 64}, viewers: newBudget(config.ViewerRate), streams: map[string]*stream{}}
}

func (r *relay) handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /fleet/api/robots/{robot}/cameras/{view}/video", r.page(r.FleetOrigin))
	mux.Handle("GET /rlark/api/v1/rlinf.io/v1alpha1/nodes/{node}/cameras/{view}/video", r.page(r.RLarkOrigin))
	if r.Reader != "" {
		mux.HandleFunc("GET /stream/{address}/{view}/small", r.lowerRelay)
	}
	return mux
}

// lowerRelay serves the relay below this one: small only, so that no high definition leaves the site.
func (r *relay) lowerRelay(w http.ResponseWriter, q *http.Request) {
	if host, _, _ := net.SplitHostPort(q.RemoteAddr); host != r.Reader {
		http.Error(w, "streams are for the relay below only", http.StatusForbidden)
		return
	}
	c := accept(w, q, func(*http.Request) bool { return true })
	if c == nil {
		return
	}
	defer c.finish()
	r.watch(c, q.PathValue("address")+"/"+q.PathValue("view")+"/small", newBudget(0))
}

// page serves a browser, for as long as origin says that this viewer may watch.
func (r *relay) page(origin string) http.HandlerFunc {
	return func(w http.ResponseWriter, q *http.Request) {
		c := accept(w, q, sameHost)
		if c == nil {
			return
		}
		defer c.finish()
		// Fleet's office entry keeps its session under a name of its own, beside RLark's on the same host.
		cookie := strings.ReplaceAll(q.Header.Get("Cookie"), "fleet_office_session=", "astribot_session=")
		address := origin + q.URL.RequestURI()
		source, refusal := r.ask(c.ctx, address, cookie)
		if refusal != nil {
			c.end(refusal)
			return
		}
		go r.askAgain(c, address, cookie)
		quality := "small"
		if r.Upstream == "" && q.URL.Query().Get("quality") == "hd" {
			quality = "hd"
		}
		r.watch(c, source+"/"+q.PathValue("view")+"/"+quality, r.viewers)
	}
}

// askAgain ends the connection once its viewer may no longer watch. One failure to learn that is let pass: Fleet and
// RLark restart.
func (r *relay) askAgain(c *connection, address, cookie string) {
	failures := 0
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-time.After(askEvery):
		}
		_, refusal := r.ask(c.ctx, address, cookie)
		if refusal == nil {
			failures = 0
			continue
		}
		failures++
		if refusal.Code != codeNoPicture || failures == 2 {
			c.end(refusal)
			return
		}
	}
}

// ask puts the viewer's own question, the address with its cookie, to Fleet or RLark: the robot's address, or why not.
func (r *relay) ask(ctx context.Context, address, cookie string) (string, *websocket.CloseError) {
	asking, cancel := context.WithTimeout(ctx, askWithin)
	defer cancel()
	question, err := http.NewRequestWithContext(asking, http.MethodGet, address, nil)
	if err != nil {
		return "", noPicture(err.Error())
	}
	question.Header.Set("Cookie", cookie)
	answer, err := r.transport.RoundTrip(question)
	if err != nil {
		if ctx.Err() == nil { // else the viewer left meanwhile
			rlarklog.GetLogger().WithName("video-relay").Info("could not ask whether a viewer may watch", "error", err.Error())
		}
		return "", noPicture("暂时问不到观看权限")
	}
	defer answer.Body.Close()
	switch answer.StatusCode {
	case http.StatusOK:
		var allowed struct{ Source string }
		if json.NewDecoder(answer.Body).Decode(&allowed) != nil || allowed.Source == "" {
			return "", noPicture("暂时问不到观看权限")
		}
		return allowed.Source, nil
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
		return "", closing(4000+answer.StatusCode, said(answer))
	default:
		return "", noPicture(said(answer))
	}
}

// said is what a refusal gives as its reason: detail in Fleet's body, message in RLark's, and the robot's encoder has it
// in the status line.
func said(answer *http.Response) string {
	var refusal struct{ Detail, Message string }
	json.NewDecoder(io.LimitReader(answer.Body, 64<<10)).Decode(&refusal)
	if refusal.Detail+refusal.Message != "" {
		return refusal.Detail + refusal.Message
	}
	_, text, _ := strings.Cut(answer.Status, " ")
	return text
}

func noPicture(reason string) *websocket.CloseError {
	return closing(codeNoPicture, reason)
}

func closing(code int, reason string) *websocket.CloseError {
	return &websocket.CloseError{Code: code, Text: strings.ToValidUTF8(reason[:min(len(reason), longestReason)], "")}
}
