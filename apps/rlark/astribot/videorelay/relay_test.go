package videorelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gorilla/websocket"
)

const (
	robotAddress = "10.254.240.41"
	fleet        = "fleet:80"
	headVideo    = "/fleet/api/robots/s1u-041/cameras/head/video"
)

// network is the machines of a test in memory, so that a test's hours pass in the bubble's time. Each name serves HTTP.
type network struct {
	t  *testing.T
	mu sync.Mutex
	on map[string]chan net.Conn
}

type addressed struct {
	net.Conn
	from string
}

func (a addressed) RemoteAddr() net.Addr { return host(a.from) }

type host string

func (host) Network() string  { return "tcp" }
func (h host) String() string { return string(h) + ":40000" }

type listener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func (l *listener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}
func (l *listener) Close() error   { l.once.Do(func() { close(l.closed) }); return nil }
func (l *listener) Addr() net.Addr { return host("here") }

func (n *network) serve(address string, handler http.Handler) {
	l := &listener{conns: make(chan net.Conn), closed: make(chan struct{})}
	n.on[address] = l.conns
	server := &http.Server{Handler: handler}
	go server.Serve(l)
	n.t.Cleanup(func() { server.Close() })
}

func (n *network) dialFrom(from string) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, _, address string) (net.Conn, error) {
		here, there := net.Pipe()
		select {
		case n.on[address] <- addressed{there, from}:
			return here, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (n *network) relay(address string, config Config) {
	r := newRelay(config)
	name, _, _ := net.SplitHostPort(address)
	r.transport.DialContext = n.dialFrom(name)
	n.serve(address, r.handler())
	n.t.Cleanup(r.transport.CloseIdleConnections)
}

func (n *network) open(address, path string, header http.Header) (*websocket.Conn, *http.Response, error) {
	if header == nil {
		header = http.Header{"Origin": {"http://" + address}, "Cookie": {"astribot_session=mine"}}
	}
	dialer := websocket.Dialer{NetDialContext: n.dialFrom("10.0.0.9")}
	return dialer.Dial("ws://"+address+path, header)
}

func box(kind string, body []byte) []byte {
	return append(append(binary.BigEndian.AppendUint32(nil, uint32(8+len(body))), kind...), body...)
}

var mp4Header = append(box("ftyp", []byte("isom")), box("moov", []byte("one track"))...)

// mp4Frame is a frame of about size bytes that says which one it is.
func mp4Frame(number, size int, key bool) []byte {
	kind := byte(1)
	if key {
		kind = 5
	}
	unit := make([]byte, size)
	unit[0] = kind
	binary.BigEndian.PutUint32(unit[1:], uint32(number))
	settings := []byte{0, 0, 0, 1, 7}
	units := append(settings, append(binary.BigEndian.AppendUint32(nil, uint32(size)), unit...)...)
	return append(box("moof", []byte("one frame")), box("mdat", units)...)
}

func numberOf(message []byte) int {
	unit := bytes.Index(message, []byte("mdat")) + 4 + 5 + 4
	return int(binary.BigEndian.Uint32(message[unit+1:]))
}
func isKey(message []byte) bool {
	return message[bytes.Index(message, []byte("mdat"))+4+5+4] == 5
}

// robot is the robot's encoder: 10 frames a second, each tenth a keyframe, as long as it is read.
type robot struct {
	mu     sync.Mutex
	size   int // bytes a frame
	frames int // 0: for ever; then silent
	asked  []string
	open   int
}

func (r *robot) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	r.asked = append(r.asked, q.URL.Path)
	r.open++
	r.mu.Unlock()
	defer func() { r.mu.Lock(); r.open--; r.mu.Unlock() }()
	if strings.HasPrefix(q.URL.Path, "/torso/") {
		http.Error(w, `{"detail": "相机没有画面"}`, http.StatusServiceUnavailable)
		return
	}
	w.Write(mp4Header)
	for i := 0; r.frames == 0 || i < r.frames; i++ {
		if _, err := w.Write(mp4Frame(i, r.size, i%10 == 0)); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-q.Context().Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
	<-q.Context().Done()
}

func (r *robot) state() (asked []string, open int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.asked), r.open
}

// judge is Fleet, answering who may watch.
type judge struct {
	mu     sync.Mutex
	status int
	asked  []*http.Request
}

func (j *judge) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.asked = append(j.asked, q)
	w.WriteHeader(j.status)
	if j.status == http.StatusOK {
		fmt.Fprintf(w, `{"source": %q}`, robotAddress)
	} else {
		fmt.Fprint(w, `{"detail": "不能看这台机器人"}`)
	}
}

func (j *judge) answer(status int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.status = status
}

// site is a robot, Fleet and the relay beside them at 5090:8890.
func site(t *testing.T, config Config) (*network, *robot, *judge) {
	t.Cleanup(func() { time.Sleep(time.Minute) }) // the last to run: everything closed before it comes to its end
	n := &network{t: t, on: map[string]chan net.Conn{}}
	r, j := &robot{size: 1000}, &judge{status: http.StatusOK}
	n.serve(robotAddress+":18892", r)
	n.serve(fleet, j)
	config.FleetOrigin = "http://" + fleet
	n.relay("5090:8890", config)
	return n, r, j
}

// watching is what a viewer got; it answers each message after delay.
type watching struct {
	conn     *websocket.Conn
	mu       sync.Mutex
	messages [][]byte
	ended    error
	endedAt  time.Time
}

func (n *network) watch(address, path string, delay time.Duration) *watching {
	n.t.Helper()
	conn, _, err := n.open(address, path, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	w := &watching{conn: conn}
	go func() {
		for {
			_, message, err := conn.ReadMessage()
			w.mu.Lock()
			if err != nil {
				w.ended, w.endedAt = err, time.Now()
				w.mu.Unlock()
				conn.Close()
				return
			}
			w.messages = append(w.messages, message)
			w.mu.Unlock()
			time.Sleep(delay)
			conn.WriteMessage(websocket.BinaryMessage, nil)
		}
	}()
	n.t.Cleanup(func() { conn.Close() })
	return w
}

func (w *watching) got() [][]byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.messages)
}

func (w *watching) end() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.ended
}

func (w *watching) endedWith(t *testing.T, code int, reason string) {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	var end *websocket.CloseError
	if !errors.As(w.ended, &end) || end.Code != code || end.Text != reason {
		t.Fatalf("ended with %v, want %d %s", w.ended, code, reason)
	}
}

// checkPlayable: the header once and first, and each frame either the next one or a keyframe.
func checkPlayable(t *testing.T, messages [][]byte) {
	t.Helper()
	if len(messages) < 2 || !bytes.Equal(messages[0], mp4Header) || !isKey(messages[1]) {
		t.Fatalf("%d messages do not start with the header and a keyframe", len(messages))
	}
	for i := 2; i < len(messages); i++ {
		if numberOf(messages[i]) != numberOf(messages[i-1])+1 && !isKey(messages[i]) {
			t.Fatalf("frame %d follows %d and is no keyframe", numberOf(messages[i]), numberOf(messages[i-1]))
		}
	}
}

func TestTwoViewersShareOnePullThatOutlivesThemByTenSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, robot, judge := site(t, Config{})
		first := n.watch("5090:8890", headVideo+"?quality=hd", 0)
		time.Sleep(2550 * time.Millisecond)
		second := n.watch("5090:8890", headVideo+"?quality=hd", 0)
		synctest.Wait()
		// The second has a picture at once: the header and what followed the last keyframe.
		if got := second.got(); len(got) != 1+6 || numberOf(got[1]) != 20 {
			t.Fatalf("the second viewer starts with %d messages", len(got))
		}
		time.Sleep(3 * time.Second)
		checkPlayable(t, first.got())
		checkPlayable(t, second.got())
		if asked, _ := robot.state(); !slices.Equal(asked, []string{"/head/hd"}) {
			t.Fatalf("the robot was asked %v", asked)
		}
		q := judge.asked[0]
		if q.RequestURI != headVideo+"?quality=hd" || q.Header.Get("Cookie") != "astribot_session=mine" || q.Header.Get("Origin") != "" {
			t.Fatalf("Fleet was asked %s with %v", q.RequestURI, q.Header)
		}
		first.conn.Close()
		second.conn.Close()
		time.Sleep(9 * time.Second)
		if _, open := robot.state(); open != 1 {
			t.Fatal("the stream did not wait for a next viewer")
		}
		third := n.watch("5090:8890", headVideo+"?quality=hd", 0) // keeps the same stream
		time.Sleep(5 * time.Second)
		third.conn.Close()
		time.Sleep(9 * time.Second)
		if asked, open := robot.state(); open != 1 || len(asked) != 1 {
			t.Fatal("the wait did not start again with the last viewer")
		}
		time.Sleep(2 * time.Second)
		if _, open := robot.state(); open != 0 {
			t.Fatal("still encoding with nobody watching")
		}
	})
}

func TestASlowViewerSkipsToTheNewestKeyframeAndDelaysNobody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, _, _ := site(t, Config{})
		fast := n.watch("5090:8890", headVideo, 0)
		slow := n.watch("5090:8890", headVideo, 2*time.Second)
		time.Sleep(30050 * time.Millisecond)
		if got := fast.got(); len(got) != 1+301 {
			t.Fatalf("the fast viewer got %d messages", len(got))
		}
		got := slow.got()
		checkPlayable(t, got)
		if newest := numberOf(got[len(got)-1]); len(got) > 20 || newest < 180 {
			t.Fatalf("the slow viewer got %d messages, the last frame %d", len(got), newest)
		}
	})
}

func TestTheQueueIsCutByAge(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := newViewer(nil)
		v.pushHeader([]byte("header"))
		push := func(from, to int) {
			for i := from; i < to; i++ {
				v.push(mp4Frame(i, 100, i%10 == 0), i%10 == 0)
				time.Sleep(100 * time.Millisecond)
			}
		}
		push(0, 6)
		if len(v.queue) != 6 {
			t.Fatalf("%d frames wait after 0.5 s, want all 6", len(v.queue))
		}
		push(6, 9) // now too old: the keyframe alone, and nothing that needs the dropped ones
		if len(v.queue) != 1 || numberOf(v.queue[0].data) != 0 {
			t.Fatalf("%d frames wait", len(v.queue))
		}
		push(9, 13)
		if string(v.take()) != "header" {
			t.Fatal("the header was dropped")
		}
		for want := 10; want < 13; want++ {
			if got := numberOf(v.take()); got != want {
				t.Fatalf("frame %d, want %d", got, want)
			}
		}
		if v.take() != nil {
			t.Fatal("more than was pushed")
		}
	})
}

func TestTheCapIsSharedAndNobodyIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const rate, viewers, seconds = 1e6, 6, 60
		n, robot, _ := site(t, Config{ViewerRate: rate})
		robot.size = 5000 // 0.4 Mbit/s a viewer, 2.4 for all
		var all []*watching
		for range viewers {
			all = append(all, n.watch("5090:8890", headVideo, 0))
		}
		time.Sleep(seconds * time.Second)
		sent := 0
		for _, w := range all {
			if err := w.end(); err != nil {
				t.Fatalf("a viewer was refused: %v", err)
			}
			got := w.got()
			checkPlayable(t, got)
			keys := 0
			for _, message := range got {
				sent += len(message)
			}
			for _, message := range got[1:] {
				if isKey(message) {
					keys++
				}
			}
			if keys < seconds/3 {
				t.Fatalf("%d keyframes in %d s", keys, seconds)
			}
			if newest := numberOf(got[len(got)-1]); newest < seconds*10-20 {
				t.Fatalf("the picture is %d frames old", seconds*10-newest)
			}
		}
		if mbit := float64(sent) * 8 / seconds; mbit > rate*1.01 || mbit < rate*0.7 {
			t.Fatalf("%.0f bit/s to viewers, the cap is %.0f", mbit, rate)
		}
	})
}

func TestAViewerThatStopsAnsweringIsClosedAndItsStreamStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, robot, _ := site(t, Config{})
		conn, _, err := n.open("5090:8890", headVideo, nil)
		if err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		for err == nil { // reads, and never answers
			_, _, err = conn.ReadMessage()
		}
		if took := time.Since(began); took < 10*time.Second || took > 11*time.Second {
			t.Fatalf("closed after %s", took)
		}
		time.Sleep(11 * time.Second)
		if _, open := robot.state(); open != 0 {
			t.Fatal("still encoding for a viewer that is gone")
		}
	})
}

func TestRefusals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, robot, judge := site(t, Config{Reader: "57"})
		for status, code := range map[int]int{401: 4401, 403: 4403, 404: 4404, 500: 4503, 302: 4503} {
			judge.answer(status)
			w := n.watch("5090:8890", headVideo, 0)
			time.Sleep(time.Second)
			w.endedWith(t, code, "不能看这台机器人")
		}
		judge.answer(200)
		w := n.watch("5090:8890", "/fleet/api/robots/s1u-041/cameras/torso/video", 0)
		time.Sleep(time.Second)
		w.endedWith(t, 4503, "相机没有画面")
		if asked, _ := robot.state(); !slices.Equal(asked, []string{"/torso/small"}) {
			t.Fatalf("the robot was asked %v", asked)
		}

		status := func(path string, header http.Header) int {
			_, answer, _ := n.open("5090:8890", path, header)
			return answer.StatusCode
		}
		if got := status(headVideo, http.Header{"Origin": {"http://elsewhere:8890"}}); got != 403 {
			t.Fatalf("a foreign page got %d", got)
		}
		if got := status(headVideo, http.Header{}); got != 403 {
			t.Fatalf("no Origin got %d", got)
		}
		if got := status("/stream/"+robotAddress+"/head/small", http.Header{}); got != 403 {
			t.Fatalf("/stream/ gave another address %d", got)
		}
		plain := &http.Transport{DialContext: n.dialFrom("10.0.0.9")}
		defer plain.CloseIdleConnections()
		q, _ := http.NewRequest("GET", "http://5090:8890"+headVideo, nil)
		answer, err := plain.RoundTrip(q)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(answer.Body)
		answer.Body.Close()
		if answer.StatusCode != 426 || strings.Contains(string(body), robotAddress) {
			t.Fatalf("a plain GET got %d %s", answer.StatusCode, body)
		}
	})
}

func TestTheOfficeEntrysSessionIsFleets(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, _, judge := site(t, Config{})
		conn, _, err := n.open("5090:8890", headVideo, http.Header{"Origin": {"http://5090:20005"}, "Cookie": {"other=1; fleet_office_session=mine"}})
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		time.Sleep(time.Second)
		if got := judge.asked[0].Header.Get("Cookie"); got != "other=1; astribot_session=mine" {
			t.Fatalf("Fleet was asked with %q", got)
		}
	})
}

func TestPermissionIsAskedAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, _, judge := site(t, Config{})
		w := n.watch("5090:8890", headVideo, 0)
		time.Sleep(5 * time.Second)
		judge.answer(503)
		time.Sleep(10 * time.Second) // one failure
		judge.answer(200)
		time.Sleep(10 * time.Second)
		judge.answer(503)
		time.Sleep(10 * time.Second) // again only one in a row
		if err := w.end(); err != nil {
			t.Fatalf("one failed check ended the video: %v", err)
		}
		time.Sleep(10 * time.Second)
		w.endedWith(t, 4503, "不能看这台机器人")

		judge.answer(200)
		w = n.watch("5090:8890", headVideo, 0)
		time.Sleep(5 * time.Second)
		judge.answer(403)
		time.Sleep(6 * time.Second)
		w.endedWith(t, 4403, "不能看这台机器人")
	})
}

func TestTheCloudRelayReadsSmallOnceFromTheOneAbove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, robot, _ := site(t, Config{Reader: "57"})
		n.relay("57:8890", Config{Upstream: "ws://5090:8890", FleetOrigin: "http://" + fleet})
		first := n.watch("57:8890", headVideo+"?quality=hd", 0)
		second := n.watch("57:8890", headVideo, 0)
		time.Sleep(3 * time.Second)
		checkPlayable(t, first.got())
		checkPlayable(t, second.got())
		if asked, _ := robot.state(); !slices.Equal(asked, []string{"/head/small"}) {
			t.Fatalf("the robot was asked %v", asked)
		}
		if _, answer, _ := n.open("57:8890", "/stream/"+robotAddress+"/head/small", http.Header{}); answer.StatusCode != 404 {
			t.Fatalf("a relay without a reader answered /stream/ with %d", answer.StatusCode)
		}
		torso := n.watch("57:8890", "/fleet/api/robots/s1u-041/cameras/torso/video", 0)
		time.Sleep(time.Second)
		torso.endedWith(t, 4503, "相机没有画面") // the robot's own words, through both
		first.conn.Close()
		second.conn.Close()
		time.Sleep(21 * time.Second)
		if _, open := robot.state(); open != 0 {
			t.Fatal("still encoding 21 s after the last viewer outside")
		}
	})
}

func TestASilentSourceEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, robot, _ := site(t, Config{})
		robot.frames = 20
		began := time.Now()
		w := n.watch("5090:8890", headVideo, 0)
		time.Sleep(20 * time.Second)
		w.endedWith(t, 4503, "相机没有画面")
		if took := w.endedAt.Sub(began); took < 6900*time.Millisecond || took > 7*time.Second {
			t.Fatalf("ended after %s, want 5 s after the last frame", took)
		}
		n.on[robotAddress+":18892"] = make(chan net.Conn) // a robot that is off: nothing answers
		began = time.Now()
		w = n.watch("5090:8890", headVideo, 0)
		time.Sleep(20 * time.Second)
		w.endedWith(t, 4503, "相机没有画面")
		if took := w.endedAt.Sub(began); took != 10*time.Second {
			t.Fatalf("ended after %s, want 10 s", took)
		}
	})
}

func TestParseRate(t *testing.T) {
	for rate, want := range map[string]float64{"": 0, "20mbit": 20e6, "2.5mbit": 2.5e6} {
		if got, err := parseRate(rate); err != nil || got != want {
			t.Errorf("%q is %f %v", rate, got, err)
		}
	}
	for _, rate := range []string{"20", "mbit", "-1mbit", "20 mbit", "20gbit"} {
		if _, err := parseRate(rate); err == nil {
			t.Errorf("%q was taken", rate)
		}
	}
}
