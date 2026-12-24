package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/pkg/tenant"
	stationv1alpha1 "github.com/rlinf/rlark/astribot/station/api/v1alpha1"
)

type robotRow struct {
	Namespace, Name, Reason string
	Status                  int
}

// robotFloor is a management plane with robots, and the Server that reaches their power services.
type robotFloor struct {
	mu    sync.Mutex
	nodes map[string]*rlarkv1alpha1.Node
	// asked are the requests the power services got: "<robot> <action>", and when.
	asked []string
	at    []time.Time
	// answer is a power service's; beforeGet and beforePatch run before the Node is read or written.
	answer                 func(w http.ResponseWriter, r *http.Request, robot, action string)
	beforeGet, beforePatch func(robot string)
	// unreadable is why no Node can be read.
	unreadable error

	g       *Gateway
	address string
}

func newRobotFloor(t *testing.T, robots ...string) *robotFloor {
	t.Helper()
	gin.SetMode(gin.TestMode)
	f := &robotFloor{nodes: map[string]*rlarkv1alpha1.Node{}, beforeGet: func(string) {}, beforePatch: func(string) {}}
	for _, name := range robots {
		f.nodes[name] = &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Namespace: "rlark-robot", Name: name, ResourceVersion: "1",
			Labels: map[string]string{stationv1alpha1.RobotPowerStateLabel: "ready"}}}
	}
	f.answer = func(w http.ResponseWriter, _ *http.Request, _, action string) {
		switch action {
		case "check":
			_, _ = io.WriteString(w, `{"before":1234.5}`)
		case "start":
			w.WriteHeader(http.StatusAccepted)
		}
	}
	services := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		robot, _ := strings.CutPrefix(r.URL.Path, "/api/nodeproxy/robot/")
		robot, isPose := strings.CutSuffix(robot, "/api/astribot/services/s1u-power/pose")
		var body struct {
			Action string
			Before json.Number
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !isPose || r.Header.Get("X-Remote-User") != "olga" || body.Action == "start" && body.Before != "1234.5" {
			t.Errorf("%s by %s: %+v", r.URL.Path, r.Header.Get("X-Remote-User"), body)
		}
		f.mu.Lock()
		f.asked, f.at = append(f.asked, robot+" "+body.Action), append(f.at, time.Now())
		f.mu.Unlock()
		f.answer(w, r, robot, body.Action)
	}))
	t.Cleanup(services.Close)
	node := func(name string) (*rlarkv1alpha1.Node, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if found, ok := f.nodes[name]; ok && f.unreadable == nil {
			return found.DeepCopy(), nil
		}
		return nil, cmp.Or(f.unreadable, error(apierrors.NewNotFound(schema.GroupResource{Resource: "nodes"}, name)))
	}
	f.g = &Gateway{config: Config{ServerAddress: services.URL}, serverTransport: &http.Transport{MaxIdleConnsPerHost: 256},
		accessors: map[string]*resourceAccessor{"nodes": {
			get: func(_ context.Context, _, name string, _ metav1.GetOptions) (any, error) {
				f.beforeGet(name)
				return node(name)
			},
			patch: func(_ context.Context, _, name string, data []byte) (any, error) {
				f.beforePatch(name)
				f.mu.Lock()
				defer f.mu.Unlock()
				patch := &rlarkv1alpha1.Node{}
				_ = json.Unmarshal(data, patch)
				stored := f.nodes[name]
				if patch.ResourceVersion != stored.ResourceVersion {
					return nil, apierrors.NewConflict(schema.GroupResource{Resource: "nodes"}, name, errors.New("modified"))
				}
				stored.Labels[stationv1alpha1.RobotPowerLabel] = patch.Labels[stationv1alpha1.RobotPowerLabel]
				stored.ResourceVersion += "1"
				return stored.DeepCopy(), nil
			},
		}}}
	serveNodes(f.g)
	t.Cleanup(f.g.serverTransport.CloseIdleConnections)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, "olga")
		c.Set(authRoleKey, c.DefaultQuery("role", roleOperator))
	})
	f.g.robotsRoutes().Register(router.Group("/robots"), requireOperator())
	gateway := httptest.NewServer(router)
	t.Cleanup(gateway.Close)
	f.address = gateway.URL
	return f
}

// send asks for something of the robots; the rows are nil when the request itself was refused or given up.
func (f *robotFloor) send(ctx context.Context, method, path, field, value string, robots ...string) (int, []robotRow) {
	list := []map[string]string{}
	for _, robot := range robots {
		list = append(list, map[string]string{"namespace": "rlark-robot", "name": robot})
	}
	body, _ := json.Marshal(map[string]any{field: value, "robots": list})
	request, _ := http.NewRequestWithContext(ctx, method, f.address+"/robots/"+path, strings.NewReader(string(body)))
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return 0, nil
	}
	defer response.Body.Close()
	var rows []robotRow
	_ = json.NewDecoder(response.Body).Decode(&rows)
	return response.StatusCode, rows
}

func (f *robotFloor) pose(ctx context.Context, action string, robots ...string) []robotRow {
	_, rows := f.send(ctx, http.MethodPost, "pose", "action", action, robots...)
	return rows
}

func (f *robotFloor) power(ctx context.Context, desired string, robots ...string) []robotRow {
	_, rows := f.send(ctx, http.MethodPut, "power", "desired", desired, robots...)
	return rows
}

func (f *robotFloor) wasAsked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func (f *robotFloor) label(robot string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.nodes[robot].Labels[stationv1alpha1.RobotPowerLabel]
}

func wantRows(t *testing.T, rows []robotRow, want ...string) {
	t.Helper()
	var got []string
	for _, row := range rows {
		reason, _, _ := strings.Cut(row.Reason, ": ")
		got = append(got, strings.TrimSpace(fmt.Sprint(row.Name, " ", row.Status, " ", reason)))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q (%+v), want %q", got, rows, want)
	}
}

func eventually(t *testing.T, what string, holds func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !holds(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(what)
		}
	}
}

func TestABatchReachesAllRobotsAtOnceThoughSomeHang(t *testing.T) {
	var robots []string
	for i := range 128 {
		robots = append(robots, fmt.Sprintf("r%03d", i))
	}
	hangs := func(robot string) bool { return robot < "r005" }
	// together checks that what the others were asked came within 300 ms, and each row is its own robot's.
	together := func(t *testing.T, f *robotFloor, action string, rows []robotRow, done, hung int) {
		var first, last time.Time
		reached := map[string]bool{}
		for i, asked := range f.asked {
			robot, what, _ := strings.Cut(asked, " ")
			if what != action || hangs(robot) {
				continue
			}
			reached[robot] = true
			if at := f.at[i]; first.IsZero() || at.Before(first) {
				first = at
			}
			if f.at[i].After(last) {
				last = f.at[i]
			}
		}
		if spread := last.Sub(first); len(reached) != 123 || spread > 300*time.Millisecond {
			t.Errorf("%s: %d robots within %s", action, len(reached), spread)
		}
		for i, row := range rows {
			if want := map[bool]int{true: hung, false: done}[hangs(robots[i])]; row.Name != robots[i] || row.Status != want {
				t.Errorf("%s: row %d is %+v", action, i, row)
			}
		}
		if len(rows) != len(robots) {
			t.Errorf("%s: %d rows", action, len(rows))
		}
	}
	for action, sent := range map[string]string{"home": "start", "stop": "stop"} {
		t.Run(action, func(t *testing.T) {
			t.Parallel()
			f := newRobotFloor(t, robots...)
			answer := f.answer
			f.answer = func(w http.ResponseWriter, r *http.Request, robot, action string) {
				if hangs(robot) {
					<-r.Context().Done()
					return
				}
				answer(w, r, robot, action)
			}
			began := time.Now()
			rows := f.pose(t.Context(), action, robots...)
			if took := time.Since(began); took > 5500*time.Millisecond {
				t.Errorf("%s took %s", action, took)
			}
			together(t, f, sent, rows, map[string]int{"home": http.StatusAccepted, "stop": http.StatusOK}[action], http.StatusBadGateway)
		})
	}
	t.Run("power", func(t *testing.T) {
		t.Parallel()
		f := newRobotFloor(t, robots...)
		others := make(chan struct{})
		f.beforeGet = func(robot string) {
			if hangs(robot) {
				<-others
			}
		}
		go func() {
			eventually(t, "the others were not written while some hung", func() bool {
				return !slices.ContainsFunc(robots[5:], func(robot string) bool { return f.label(robot) == "" })
			})
			close(others)
		}()
		for i, row := range f.power(t.Context(), "ready", robots...) {
			if row.Name != robots[i] || row.Status != http.StatusOK || !strings.HasPrefix(f.label(row.Name), "ready.") {
				t.Errorf("row %d: %+v, %s", i, row, f.label(row.Name))
			}
		}
	})
}

func TestWhatACallerWhoGoesAwayAskedFor(t *testing.T) {
	f := newRobotFloor(t, "r1", "r2")
	// Home: r2's permit comes after the caller went away, so nothing starts it.
	permitted := make(chan struct{})
	answer := f.answer
	f.answer = func(w http.ResponseWriter, r *http.Request, robot, action string) {
		if robot == "r2" && action == "check" {
			<-permitted
		}
		answer(w, r, robot, action)
	}
	ctx, leave := context.WithCancel(t.Context())
	go f.pose(ctx, "home", "r1", "r2")
	eventually(t, "r1 was not started", func() bool {
		return slices.Contains(f.wasAsked(), "r1 start") && slices.Contains(f.wasAsked(), "r2 check")
	})
	leave()
	time.Sleep(100 * time.Millisecond) // the Gateway sees the connection close
	close(permitted)
	time.Sleep(100 * time.Millisecond)
	if asked := f.wasAsked(); slices.Contains(asked, "r2 start") {
		t.Fatal(asked)
	}

	// Stop: the attempts go on.
	f = newRobotFloor(t, "r1")
	f.answer = func(w http.ResponseWriter, _ *http.Request, _, _ string) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	ctx, leave = context.WithCancel(t.Context())
	go f.pose(ctx, "stop", "r1")
	stops := func() int { return len(f.wasAsked()) }
	eventually(t, "no stop", func() bool { return stops() == 1 })
	leave()
	eventually(t, "the stop was given up", func() bool { return stops() == 3 })

	// Power: what was asked is written.
	f = newRobotFloor(t, "r1")
	read := make(chan struct{})
	waiting := make(chan struct{})
	f.beforeGet = func(string) { close(waiting); <-read }
	ctx, leave = context.WithCancel(t.Context())
	go f.power(ctx, "off", "r1")
	<-waiting
	leave()
	time.Sleep(100 * time.Millisecond)
	close(read)
	eventually(t, "the power was not written", func() bool { return strings.HasPrefix(f.label("r1"), "off.") })
}

func TestHomeIsStartedOnTheRobotsPermitOnly(t *testing.T) {
	f := newRobotFloor(t, "r1")
	answers := func(check, start int, text string) {
		f.mu.Lock()
		f.asked = nil
		f.mu.Unlock()
		f.answer = func(w http.ResponseWriter, _ *http.Request, _, action string) {
			w.WriteHeader(map[string]int{"check": check, "start": start, "stop": check}[action])
			_, _ = io.WriteString(w, text)
		}
	}
	for _, test := range []struct {
		check, start int
		answer, want string
		sent         int
	}{
		{200, 202, `{"before":1234.5}`, "r1 202", 2},
		{200, 409, `{"before":1234.5,"reason":"just_stopped"}`, "r1 409 just_stopped", 2},
		{200, 502, `{"before":1234.5}`, "r1 504 unknown", 2},
		{409, 202, `{"reason":"claimed","state":{}}`, "r1 409 claimed", 1},
		{400, 202, `{"detail":"unsupported action"}`, "r1 502 not_started", 1},
		{404, 202, `404 page not found`, "r1 502 not_started", 1},
	} {
		answers(test.check, test.start, test.answer)
		wantRows(t, f.pose(t.Context(), "home", "r1"), test.want)
		if asked := f.wasAsked(); len(asked) != test.sent {
			t.Fatalf("%+v: %v", test, asked)
		}
	}
	// A Node that cannot be read in time started nothing: its 504 is not the one of a start that is not answered.
	f.unreadable = apierrors.NewTimeoutError("kcp is slow", 1)
	answers(200, 202, `{"before":1234.5}`)
	wantRows(t, f.pose(t.Context(), "home", "r1"), "r1 502 not_started")
	if asked := f.wasAsked(); len(asked) != 0 {
		t.Fatal(asked)
	}
	f.unreadable = nil
	// A start that is not answered may have been taken.
	f.answer = func(w http.ResponseWriter, r *http.Request, _, action string) {
		if action == "start" {
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, `{"before":1234.5}`)
	}
	wantRows(t, f.pose(t.Context(), "home", "r1"), "r1 504 unknown")
	// A stop the vendor did not take is told again.
	answers(503, 0, `{"detail":"the vendor did not take pose_stop"}`)
	wantRows(t, f.pose(t.Context(), "stop", "r1"), "r1 502 unconfirmed")
	if asked := f.wasAsked(); len(asked) != 3 {
		t.Fatal(asked)
	}
}

func TestEachRobotIsJudgedByItself(t *testing.T) {
	f := newRobotFloor(t, "plain", "vendors", "robot")
	delete(f.nodes["plain"].Labels, stationv1alpha1.RobotPowerStateLabel)
	f.nodes["vendors"].Labels[stationv1alpha1.RobotHolderLabel] = stationv1alpha1.RobotHeldVendor
	all := []string{"plain", "vendors", "gone", "robot"}
	wantRows(t, f.power(t.Context(), "ready", all...), "plain 409 no_power_service", "vendors 409 held_by_vendor", "gone 404 not_found", "robot 200")
	wantRows(t, f.pose(t.Context(), "home", all...), "plain 409 no_power_service", "vendors 409 held_by_vendor", "gone 404 not_found", "robot 202")
	// A robot just taken over, whose power service has not reported on its new Node yet, takes a desired power (its
	// service applies it once it runs), not a movement.
	f.nodes["plain"].Labels["rlark.io/robot-model"] = "s1u"
	wantRows(t, f.power(t.Context(), "off", "plain"), "plain 200")
	wantRows(t, f.pose(t.Context(), "home", "plain"), "plain 409 no_power_service")
	// A stop asks for nothing and reads nothing: it goes out while the management plane is slow.
	f.beforeGet = func(robot string) { t.Errorf("the stop read %s", robot) }
	wantRows(t, f.pose(t.Context(), "stop", all...), "plain 200", "vendors 200", "gone 200", "robot 200")

	for _, refused := range [][3]string{{"PUT", "power", "on"}, {"POST", "pose", "hold"}, {"POST", "pose", "start"}} {
		field := map[string]string{"power": "desired", "pose": "action"}[refused[1]]
		if status, _ := f.send(t.Context(), refused[0], refused[1], field, refused[2], "robot"); status != http.StatusBadRequest {
			t.Errorf("%v: %d", refused, status)
		}
	}
	if status, _ := f.send(t.Context(), http.MethodPost, "pose", "action", "stop", ""); status != http.StatusBadRequest {
		t.Errorf("a robot without a name: %d", status)
	}
	for path, method := range map[string]string{"pose?role=viewer": http.MethodPost, "power?role=viewer": http.MethodPut} {
		if status, _ := f.send(t.Context(), method, path, "action", "stop", "robot"); status != http.StatusForbidden {
			t.Errorf("%s: %d", path, status)
		}
	}
}

// Nodes have no tenants for now; should they have, a robot of another tenant is not there for the caller.
func TestARobotOfAnotherTenantIsNotThere(t *testing.T) {
	f := newRobotFloor(t, "ours", "theirs")
	f.nodes["theirs"].Labels[tenant.IDLabel] = "other"
	routes := f.g.robotsRoutes()
	routes.TenantScope = func(*gin.Context) (func(metav1.Object) bool, bool) {
		return func(node metav1.Object) bool { return tenant.IDOf(node) == tenant.DefaultID }, true
	}
	router := gin.New()
	routes.Register(router.Group("/robots", func(c *gin.Context) { c.Set(authSubjectKey, "olga") }), func(*gin.Context) {})
	server := httptest.NewServer(router)
	defer server.Close()
	f.address = server.URL
	wantRows(t, f.power(t.Context(), "off", "ours", "theirs"), "ours 200", "theirs 404 not_found")
	wantRows(t, f.pose(t.Context(), "home", "ours", "theirs"), "ours 202", "theirs 404 not_found")
	wantRows(t, f.pose(t.Context(), "stop", "ours", "theirs"), "ours 200", "theirs 404 not_found")
	if asked := f.wasAsked(); slices.ContainsFunc(asked, func(asked string) bool { return strings.HasPrefix(asked, "theirs") }) {
		t.Fatal(asked)
	}
}

func TestAPowerWrittenLateDoesNotUndoALaterOne(t *testing.T) {
	// Held up before its read or before its write, the ready asked for first finds the off asked for after it.
	for _, heldUp := range []string{"read", "write"} {
		f := newRobotFloor(t, "r1")
		var once sync.Once
		arrived, proceed := make(chan struct{}), make(chan struct{})
		hold := func(string) {
			first := false
			once.Do(func() { first = true })
			if first {
				close(arrived)
				<-proceed
			}
		}
		if heldUp == "read" {
			f.beforeGet = hold
		} else {
			f.beforePatch = hold
		}
		late := make(chan []robotRow, 1)
		go func() { late <- f.power(t.Context(), "ready", "r1") }()
		<-arrived
		time.Sleep(5 * time.Millisecond)
		wantRows(t, f.power(t.Context(), "off", "r1"), "r1 200")
		close(proceed)
		wantRows(t, <-late, "r1 409 superseded")
		if label := f.label("r1"); !strings.HasPrefix(label, "off.") {
			t.Fatalf("held up before its %s: %s", heldUp, label)
		}
	}
	// Another's changes of the Node meanwhile, however many, are no reason to refuse the latest order.
	f := newRobotFloor(t, "r1")
	changes := 20
	f.beforePatch = func(string) {
		if changes--; changes >= 0 {
			f.mu.Lock()
			f.nodes["r1"].ResourceVersion += "x"
			f.mu.Unlock()
		}
	}
	wantRows(t, f.power(t.Context(), "ready", "r1"), "r1 200")
}
