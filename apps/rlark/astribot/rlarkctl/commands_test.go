package rlarkctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/spf13/cobra"
)

// fakeConsole answers "METHOD /path" with a text, or a function's, and keeps what was asked.
type fakeConsole struct {
	*httptest.Server
	answers map[string]any
	mu      sync.Mutex
	asked   []string
}

func console(t *testing.T, answers map[string]any) *fakeConsole {
	t.Helper()
	f := &fakeConsole{answers: answers}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.asked = append(f.asked, strings.TrimSpace(r.Method+" "+r.RequestURI+" "+string(body)))
		f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch answer := f.answers[r.Method+" "+r.URL.Path].(type) {
		case string:
			_, _ = io.WriteString(w, answer)
		case func(http.ResponseWriter, *http.Request):
			r.Body = io.NopCloser(bytes.NewReader(body))
			answer(w, r)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"nothing here"}`)
		}
	}))
	t.Cleanup(f.Close)
	t.Setenv("RLARKCTL_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("RLARKCTL_URL", f.URL)
	t.Setenv("RLARKCTL_TOKEN", "token")
	pollInterval = time.Millisecond
	return f
}

// sent are the requests that change something, without their queries' noise.
func (f *fakeConsole) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(f.asked), func(asked string) bool { return strings.HasPrefix(asked, "GET ") })
}

func run(args ...string) (string, error) { return runWith("", args...) }

func runWith(input string, args ...string) (string, error) {
	root := &cobra.Command{Use: "rlarkctl", SilenceErrors: true}
	root.AddCommand(Commands()...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetIn(strings.NewReader(input))
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

func want(t *testing.T, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got\n%v\nwant\n%v", got, want)
	}
}

// in answers the calls one after the other, the last one again.
func in(answers ...string) func(http.ResponseWriter, *http.Request) {
	var mu sync.Mutex
	return func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_, _ = io.WriteString(w, answers[0])
		if len(answers) > 1 {
			answers = answers[1:]
		}
	}
}

const (
	oneNode    = `{"items":[{"metadata":{"name":"s1u-1","namespace":"agent-a","labels":{"rlark.io/robot-model":"s1u"}},"status":{"kubernetesNodeUID":"uid-1"}}]}`
	oneCluster = `{"data":[{"id":"a","agentNamespace":"agent-a"}]}`
	node1      = nodes + "/s1u-1"
)

func TestLoginKeepsTheSessionForItsOwnAddressOnly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if r.URL.Path != "/api/iam/login" || body["username"] != "alex" || body["password"] != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"wrong password"}`)
			return
		}
		_, _ = io.WriteString(w, `{"token":"session","role":"admin","expiresAt":"soon"}`)
	}))
	defer server.Close()
	file := filepath.Join(t.TempDir(), "rlarkctl", "config.json")
	t.Setenv("RLARKCTL_CONFIG", file)
	t.Setenv("RLARKCTL_URL", "")
	t.Setenv("RLARKCTL_TOKEN", "")
	if _, err := signIn(t.Context(), server.URL, "alex", "no"); err == nil || !strings.Contains(err.Error(), "wrong password") {
		t.Fatal(err)
	}
	session, err := signIn(t.Context(), server.URL, "alex", "pw")
	if err != nil {
		t.Fatal(err)
	}
	if err := session.save(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}
	for address, token := range map[string]string{"": "session", server.URL + "/": "session", "http://elsewhere": ""} {
		c, err := (&target{url: address}).client()
		if err != nil || c.token != token {
			t.Fatal(address, c.token, err)
		}
	}
	// A program has no terminal to type a password at.
	if _, err := run("login", "--url", server.URL); err == nil || !strings.Contains(err.Error(), "terminal") {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil {
		t.Fatal("a config others read was taken")
	}
}

func TestRobotMotionIsRefused(t *testing.T) {
	f := console(t, map[string]any{"POST " + node1 + "/robot-pose": `{}`, "GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster})
	for _, path := range []string{node1 + "/robot-pose?namespace=a", node1 + "/robot-pose/", node1 + "/robot%2Dpose", node1 + "/x/../robot-pose"} {
		if _, err := run("api", "POST", path, "-d", `{"pose":"home","action":"hold"}`); err != errMotion {
			t.Fatal(path, err)
		}
	}
	if _, err := run("api", "post", node1+"/robot-pose", "--content-type", "text/plain", "-d", `{"action":"stop","Action":"hold"}`); err == nil {
		t.Fatal("a body that names the action twice was sent")
	}
	if _, err := run("robot", "stop-move", "s1u-1"); err != nil {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{"POST " + node1 + `/robot-pose?namespace=agent-a {"pose":"home","action":"stop"}`})
}

func TestListsAreReadWholeSelectedAndPrinted(t *testing.T) {
	console(t, map[string]any{"GET " + crds + "jobs": func(w http.ResponseWriter, r *http.Request) {
		// What the database keeps counts a total and pages by offset.
		if r.URL.Query().Get("offset") == "1" {
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"b"},"status":{"phase":"Failed"}}],"total":2}`)
			return
		}
		_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"a"},"status":{"phase":"Running"}}],"total":2}`)
	}})
	out, err := run("job", "list")
	if err != nil || !strings.HasPrefix(out, "NAME") || !strings.Contains(out, "\na ") || !strings.Contains(out, "\nb ") {
		t.Fatal(out, err)
	}
	out, err = run("job", "list", "--select", "status.phase=Failed", "-o", "json")
	if err != nil || strings.Contains(out, `"a"`) || !strings.Contains(out, `"b"`) {
		t.Fatal(out, err)
	}
}

func TestDestructiveOperationsAskAndAct(t *testing.T) {
	f := console(t, map[string]any{
		"GET " + crds + "jobs":           `{"items":[{"metadata":{"name":"smoke-1"},"status":{"phase":"Running"}},{"metadata":{"name":"train"},"status":{"phase":"Running"}},{"metadata":{"name":"smoke-2"},"status":{"phase":"Running"}}]}`,
		"PATCH " + crds + "jobs/smoke-1": `{}`, "PATCH " + crds + "jobs/smoke-2": `{}`,
	})
	if _, err := run("job", "stop", "--select", "metadata.name~smoke"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{})
	if _, err := run("job", "stop", "--select", "metadata.name~smoke", "--select", "status.phase=Running", "--yes"); err != nil {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{`PATCH ` + crds + `jobs/smoke-1 {"spec":{"suspended":true}}`, `PATCH ` + crds + `jobs/smoke-2 {"spec":{"suspended":true}}`})
	if _, err := run("job", "stop", "absent", "smoke-1", "--yes"); err == nil || !strings.Contains(err.Error(), "absent: HTTP 404: nothing here") {
		t.Fatal(err)
	}
	if len(f.sent()) != 4 {
		t.Fatal("a refusal kept the others from being done", f.sent())
	}
}

func TestBodies(t *testing.T) {
	f := console(t, map[string]any{
		"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster, "PATCH " + node1: `{}`, "PATCH " + crds + "jobs/j": `{}`,
		"POST /api/v1/station/machines/admit":                    `{"machines":[]}`,
		"POST " + crds + "domains":                               `{"metadata":{"name":"d"}}`,
		"POST /api/v1/image-registries":                          `{}`,
		"DELETE " + crds + "tasks/t":                             ``,
		"DELETE /api/v1/storage/storageclass/s/object/a b/c.txt": `{}`,
	})
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"node", "annotate", "s1u-1", "rlark.io/city=shenzhen", "rlark.io/gpu-model-"},
		{"job", "set-tags", "j", "team=a,b", "kind=test"},
		{"machine", "admit", "m1=336", "m2", "--cluster-id", "a"},
		{"domain", "create", "d"},
		{"registry", "create", "--name", "r", "--clusters", "a,b", "--mode", "Selected", "-d", "registry: host:5000", "--password-file", password},
		{"task", "delete", "t", "--namespace", "agent-a", "-y"},
		{"storage", "rm", "s", "a b/c.txt", "-y"},
	} {
		if out, err := run(args...); err != nil {
			t.Fatal(args, out, err)
		}
	}
	want(t, strings.Join(f.sent(), "\n"), strings.Join([]string{
		`PATCH ` + node1 + `?namespace=agent-a {"metadata":{"annotations":{"rlark.io/city":"shenzhen","rlark.io/gpu-model":null}}}`,
		`PATCH ` + crds + `jobs/j {"spec":{"tags":[{"key":"team","values":["a","b"]},{"key":"kind","values":["test"]}]}}`,
		`POST /api/v1/station/machines/admit {"cluster_id":"a","machine_type":"Robot","machines":[{"name":"m1","number":336},{"name":"m2"}]}`,
		`POST ` + crds + `domains {"apiVersion":"rlinf.io/v1alpha1","kind":"Domain","metadata":{"name":"d"},"spec":{"cidr":"10.244.0.0/16"}}`,
		`POST /api/v1/image-registries {"clusterSelection":{"clusters":["a","b"],"mode":"Selected"},"name":"r","password":"secret","registry":"host:5000"}`,
		`DELETE ` + crds + `tasks/t?namespace=agent-a`,
		`DELETE /api/v1/storage/storageclass/s/object/a%20b/c.txt`,
	}, "\n"))
	// A password that is nowhere is not asked of a program.
	if _, err := run("registry", "create", "--name", "r", "--registry", "x"); err == nil || !strings.Contains(err.Error(), "--password-file") {
		t.Fatal(err)
	}
}

func TestSecretAnswersGoToAFile(t *testing.T) {
	console(t, map[string]any{"POST /api/v1/service-accounts/fleet/token": `{"token":"rlsa.secret"}`})
	out := filepath.Join(t.TempDir(), "token")
	printed, err := run("serviceaccount", "rotate", "fleet", "--yes", "--out", out)
	if err != nil || strings.Contains(printed, "secret") {
		t.Fatal(printed, err)
	}
	data, err := os.ReadFile(out)
	info, _ := os.Stat(out)
	if err != nil || !strings.Contains(string(data), "rlsa.secret") || info.Mode().Perm() != 0o600 {
		t.Fatal(string(data), info.Mode(), err)
	}
}

func TestWaitIgnoresWhatAnEarlierSpecLeft(t *testing.T) {
	job := func(generation, observed int, phase string) string {
		return fmt.Sprintf(`{"metadata":{"uid":"u","generation":%d},"status":{"observedGeneration":%d,"phase":"%s"}}`, generation, observed, phase)
	}
	console(t, map[string]any{
		"POST " + crds + "jobs/j/start": job(3, 2, "Stopped"),
		"GET " + crds + "jobs/j":        in(job(3, 2, "Stopped"), job(3, 3, "Pending"), job(3, 3, "Running")),
		"POST " + crds + "jobs/k/start": job(3, 2, "Stopped"),
		"GET " + crds + "jobs/k":        in(job(3, 3, "Pending"), job(3, 3, "Failed")),
	})
	if _, err := run("job", "start", "j", "--wait"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("job", "start", "k", "--wait"); err == nil || !strings.Contains(err.Error(), "Failed") {
		t.Fatal(err)
	}
	if _, err := run("job", "wait", "k", "--until", "Succeeded", "--fail", "", "--timeout", "20ms"); err == nil || !strings.Contains(err.Error(), "not done after") {
		t.Fatal(err)
	}
}

func TestJobCleanStartWaitsForTheWorkers(t *testing.T) {
	f := console(t, map[string]any{
		"PATCH " + crds + "jobs/j": `{"metadata":{"generation":2}}`,
		"GET " + crds + "jobs/j": in(`{"status":{"phase":"Stopped","observedGeneration":1}}`,
			`{"status":{"phase":"Stopped","observedGeneration":2,"tasks":[{"phase":"Running"}]}}`,
			`{"status":{"phase":"Stopped","observedGeneration":2,"tasks":[{"phase":"Stopped"}]}}`),
		"POST " + crds + "jobs/j/start": `{}`,
	})
	if _, err := run("job", "clean-start", "j", "--yes"); err != nil {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{"PATCH " + crds + `jobs/j {"spec":{"suspended":true}}`, "POST " + crds + "jobs/j/start"})
	if len(f.asked) != 5 {
		t.Fatal(f.asked)
	}
}

func TestJobLogsReadsEveryPageOnce(t *testing.T) {
	entry := func(second int, line string) string {
		return fmt.Sprintf(`{"timestamp":"2026-12-01T00:00:%02dZ","line":"%s","labels":{"pod":"w","task":"j-learner"}}`, second, line)
	}
	console(t, map[string]any{"GET " + crds + "jobs/j/logs": func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "" {
			_, _ = io.WriteString(w, `{"entries":[`+entry(1, "one")+`],"hasMore":true,"nextCursor":"c"}`)
			return
		}
		_, _ = io.WriteString(w, `{"entries":[`+entry(1, "one")+","+entry(2, "two")+`]}`)
	}, "GET " + crds + "jobs/k/logs": `{"pods":[{"podName":"w","taskName":"k-env","logs":"a\nb\n"}]}`})
	out, err := run("job", "logs", "j")
	want(t, out, "2026-12-01T00:00:01Z [w] one\n2026-12-01T00:00:02Z [w] two\n")
	if err != nil {
		t.Fatal(err)
	}
	out, err = run("job", "logs", "k", "--csv")
	want(t, out, "timestamp,worker,role,message\n,w,k-env,a\n,w,k-env,b\n")
	if err != nil {
		t.Fatal(err)
	}
}

func TestDesiredPowerIsTheConsolesButtons(t *testing.T) {
	for _, test := range [][3]string{
		{"on", "off", "powered"}, {"on", "powered", "powered"}, {"on", "ready", "ready"}, {"on", "", "ready"},
		{"driver-on", "off", "ready"}, {"driver-off", "off", "off"}, {"driver-off", "ready", "powered"}, {"off", "ready", "off"},
	} {
		want(t, desiredPower(test[0], test[1]), test[2])
	}
}

func TestRobotPowerWaitsForTheReport(t *testing.T) {
	state := func(label string) string {
		return `{"metadata":{"labels":{"rlark.io/power-state":"` + label + `","rlark.io/power-desired":"ready"},"annotations":{"rlark.io/power":"{\"waiting\":\"the driver stops\"}"}}}`
	}
	f := console(t, map[string]any{"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster,
		"GET " + node1: in(state("ready"), state("ready"), state("off")), "PUT " + node1 + "/robot-power": `{}`})
	out, err := run("robot", "power", "off", "s1u-1", "--yes")
	if err != nil || !strings.Contains(out, "the driver stops") || !strings.Contains(out, "is off") {
		t.Fatal(out, err)
	}
	want(t, f.sent(), []string{"PUT " + node1 + `/robot-power?namespace=agent-a {"desired":"off"}`})
	f.answers["GET "+node1] = state("estop")
	if _, err := run("robot", "power", "on", "s1u-1", "--yes", "--timeout", "20ms"); err == nil || !strings.Contains(err.Error(), "it reports estop") {
		t.Fatal(err)
	}
}

func TestRobotTakeoverWaitsUntilItChangedHands(t *testing.T) {
	machine := func(fields string) string {
		return `{"items":[{"node_name":"s1u-1","cluster_id":"a",` + fields + `}]}`
	}
	f := console(t, map[string]any{"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster, "PUT " + node1 + "/robot-holder": `{"holder":"rlark"}`,
		"GET /api/v1/station/machines": in(machine(`"holder":"rlark","phase":"Admitted","join":{"stage":"Push"}`), machine(`"holder":"rlark","phase":"Joined"`)),
		"GET " + node1:                 in(`{"metadata":{"labels":{"rlark.io/robot-holder":"vendor"}}}`, `{"metadata":{"labels":{"rlark.io/robot-holder":"rlark"}}}`)})
	out, err := run("robot", "takeover", "--select", "metadata.name=s1u-1", "--yes")
	if err != nil || !strings.Contains(out, "Push") || !strings.Contains(out, "held by rlark") {
		t.Fatal(out, err)
	}
	want(t, f.sent(), []string{"PUT " + node1 + `/robot-holder?namespace=agent-a {"holder":"rlark"}`})
	f.answers["GET /api/v1/station/machines"] = machine(`"holder":"vendor","phase":"Admitted","problem":"Busy","message":"a Run holds it"`)
	if _, err := run("robot", "return", "s1u-1", "--yes"); err == nil || !strings.Contains(err.Error(), "a Run holds it") {
		t.Fatal(err)
	}
}

func TestRobotRebootIsOfTheVerifiedMachineOnce(t *testing.T) {
	node := func(uid, more string) string {
		return `{"metadata":{"resourceVersion":"7"` + more + `},"status":{"kubernetesNodeUID":"` + uid + `"}}`
	}
	var request string
	f := console(t, map[string]any{"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster,
		"GET /api/v1/station/stations/s1u-1": `{"spec":{"nodeUID":"uid-1"}}`,
		"GET " + node1:                       node("another", "")})
	if _, err := run("robot", "reboot", "s1u-1", "--yes"); err == nil || !strings.Contains(err.Error(), "not the machine") {
		t.Fatal(err)
	}
	f.answers["GET "+node1] = node("uid-1", `,"labels":{"rlark.io/restart-request":"ui-1"}`)
	if _, err := run("robot", "reboot", "s1u-1", "--yes"); err == nil || !strings.Contains(err.Error(), "ui-1 is not over") {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{})
	f.answers["GET "+node1] = func(w http.ResponseWriter, _ *http.Request) {
		if request == "" {
			_, _ = io.WriteString(w, node("uid-1", ""))
			return
		}
		_, _ = io.WriteString(w, node("uid-1", `,"annotations":{"rlark.io/restart-request-state":"{\"profile\":\"`+request+`\",\"done\":\"now\"}"}`))
	}
	f.answers["PATCH "+node1] = func(_ http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		body := decode(data)
		request = text(body, "metadata.labels[rlark.io/restart-request]")
		want(t, text(body, "metadata.resourceVersion"), "7")
	}
	out, err := run("robot", "reboot", "s1u-1", "--yes")
	if err != nil || !strings.Contains(out, "booted now") {
		t.Fatal(out, err)
	}
}

func TestNodeRemoveIsOfTheVerifiedInstance(t *testing.T) {
	f := console(t, map[string]any{"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster,
		"GET " + crds + "pods":                   `{"items":[{"metadata":{"name":"p","namespace":"agent-a"},"spec":{"taskName":"j-env"},"status":{"node":"s1u-1","phase":"Running"}}]}`,
		"GET /api/v1/station/stations":           `{"items":[{"metadata":{"name":"s1u-1","namespace":"agent-a"},"spec":{"nodeUID":"uid-1"},"status":{"node":{"state":"Bound"}}}]}`,
		"POST /api/v1/station/node-operations":   `{"metadata":{"name":"op"}}`,
		"GET /api/v1/station/node-operations/op": in(`{"status":{"phase":"Running","stage":"Drain"}}`, `{"status":{"phase":"Blocked","conditions":[{"message":"stuck"}]}}`)})
	if _, err := run("node", "remove", "s1u-1", "--yes"); err == nil || !strings.Contains(err.Error(), "it is Blocked") {
		t.Fatal(err)
	}
	if sent := f.sent(); len(sent) != 1 || !strings.Contains(sent[0], `"node_uid":"uid-1"`) || !strings.Contains(sent[0], `"cluster_id":"a"`) {
		t.Fatal(sent)
	}
}

func TestReadModifyWrites(t *testing.T) {
	f := console(t, map[string]any{
		"GET /api/v1/station/site-network/spec": `{"resourceVersion":"9","nodes":[{"clusterID":"a","nodeName":"hub","relay":false,"endpoints":[{"scope":"Public"}],"keep":1},{"clusterID":"a","nodeName":"n"}]}`,
		"PUT /api/v1/station/site-network/spec": `{}`,
		"GET /api/v1/clusters/a/addons/x":       `{"data":{"spec":{"addonName":"x","version":"1","values":{"k":"v","l":"m"}}}}`,
		"PUT /api/v1/clusters/a/addons/x":       `{}`,
		"GET /api/v1/ssh-user-keys":             `[{"index":0,"user":"alex","public_key":"ssh-ed25519 AAAA one"},{"index":1,"user":"alex","public_key":"ssh-ed25519 BBBB"}]`,
		"DELETE /api/v1/ssh-user-keys/1":        `{}`,
		"GET /api/iam/users":                    `{"users":[{"id":"u1","username":"bo","displayName":"Bo","role":"viewer"}]}`,
		"PUT /api/iam/users/u1":                 `{}`,
	})
	for _, args := range [][]string{
		{"network", "relay", "a", "hub", "on", "-y"}, {"addon", "configure", "a", "x", "--version", "2", "--values", "l=n", "-y"},
		{"sshkey", "delete", "alex", "ssh-ed25519 BBBB a comment", "-y"}, {"user", "disable", "bo", "-y"},
	} {
		if _, err := run(args...); err != nil {
			t.Fatal(args, err)
		}
	}
	want(t, strings.Join(f.sent(), "\n"), strings.Join([]string{
		`PUT /api/v1/station/site-network/spec {"nodes":[{"clusterID":"a","endpoints":[{"scope":"Public"}],"keep":1,"nodeName":"hub","relay":true},{"clusterID":"a","nodeName":"n"}],"resourceVersion":"9"}`,
		`PUT /api/v1/clusters/a/addons/x {"addonName":"x","values":{"k":"v","l":"n"},"version":"2"}`,
		`DELETE /api/v1/ssh-user-keys/1?user=alex`,
		`PUT /api/iam/users/u1 {"disabled":true,"displayName":"Bo","role":"viewer"}`,
	}, "\n"))
}

func TestStorageFiles(t *testing.T) {
	signed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the token went to the storage")
		}
		_, _ = io.WriteString(w, "content")
	}))
	defer signed.Close()
	console(t, map[string]any{
		"POST /api/v1/storage/storageclass/s/upload": func(_ http.ResponseWriter, r *http.Request) {
			reader, err := r.MultipartReader()
			if err != nil {
				t.Error(err)
				return
			}
			part, err := reader.NextPart()
			if err != nil || !strings.Contains(part.Header.Get("Content-Disposition"), `filename="dir/f.txt"`) {
				t.Error(part, err)
				return
			}
			data, _ := io.ReadAll(part)
			want(t, string(data), "content")
		},
		"GET /api/v1/storage/storageclass/s/object/dir/f.txt": `{"url":"` + signed.URL + `/x"}`,
	})
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("storage", "upload", "s", file, "--prefix", "dir/"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("storage", "download", "s", "dir/f.txt", filepath.Join(dir, "got")); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "got"))
	want(t, string(data), "content")
}

// terminalPod is a worker's end of the terminal: a shell that says its input back and ends with it, and one file.
func terminalPod(t *testing.T, file *[]byte) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		upgrader := websocket.Upgrader{}
		connection, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer connection.Close()
		receiving := false
		for {
			kind, data, err := connection.ReadMessage()
			if err != nil {
				return
			}
			switch message := string(data); {
			case kind == websocket.BinaryMessage && receiving:
				*file = append(*file, data...)
			case kind == websocket.BinaryMessage:
				_ = connection.WriteMessage(websocket.BinaryMessage, data)
				if strings.Contains(message, "exit 3") {
					_ = connection.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1000, "terminal exited with code 3"), time.Now().Add(time.Second))
					return
				}
			case strings.Contains(message, `"file-upload"`):
				receiving = true
			case strings.Contains(message, `"file-upload-end"`):
				_ = connection.WriteMessage(websocket.TextMessage, []byte(`{"type":"file-transfer-done","success":true}`))
				return
			case strings.Contains(message, "absent"):
				_ = connection.WriteMessage(websocket.TextMessage, []byte(`{"type":"file-transfer-done","success":false,"error":"no such file"}`))
				return
			case strings.Contains(message, `"file-download"`):
				// The shell's prompt may come first; it is not the file's.
				_ = connection.WriteMessage(websocket.BinaryMessage, []byte("$ "))
				_ = connection.WriteMessage(websocket.TextMessage, fmt.Appendf(nil, `{"type":"file-download-start","size":%d}`, len(*file)))
				_ = connection.WriteMessage(websocket.BinaryMessage, *file)
				_ = connection.WriteMessage(websocket.TextMessage, []byte(`{"type":"file-download-end"}`))
				return
			}
		}
	}
}

func TestPodTerminalAndFiles(t *testing.T) {
	var file []byte
	console(t, map[string]any{"GET " + crds + "pods/p/terminal": terminalPod(t, &file)})
	out, err := runWith("exit 3\n", "pod", "terminal", "p")
	if err == nil || !strings.Contains(err.Error(), "ended with 3") || !strings.Contains(out, "exit 3") {
		t.Fatal(out, err)
	}
	dir := t.TempDir()
	content := bytes.Repeat([]byte("x"), 100<<10)
	if err := os.WriteFile(filepath.Join(dir, "up"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("pod", "upload", "p", filepath.Join(dir, "up")); err != nil || !bytes.Equal(file, content) {
		t.Fatal(len(file), err)
	}
	if _, err := run("pod", "download", "p", "/x/up", filepath.Join(dir, "down")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "down")); !bytes.Equal(got, content) {
		t.Fatal(len(got))
	}
	if _, err := run("pod", "download", "p", "/absent", filepath.Join(dir, "none")); err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatal(err)
	}
}
