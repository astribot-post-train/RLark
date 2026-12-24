package rlarkctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"github.com/rlinf/rlark/apps/rlark/astribot/release"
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

// question is what a command asks before it acts; without --yes, with no terminal, it then does nothing.
func question(t *testing.T, args ...string) string {
	t.Helper()
	var asked bytes.Buffer
	if _, err := runInto(&asked, "", args...); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatal(args, err)
	}
	return asked.String()
}

func runWith(input string, args ...string) (string, error) {
	return runInto(io.Discard, input, args...)
}

func runInto(said io.Writer, input string, args ...string) (string, error) {
	root := &cobra.Command{Use: "rlarkctl", SilenceErrors: true}
	root.AddCommand(Commands()...)
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(said)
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
	const pose, home = crds + "robots/pose", `{"action":"home","robots":[{"namespace":"agent-a","name":"s1u-1"}]}`
	f := console(t, map[string]any{"POST " + pose: `[{"namespace":"agent-a","name":"s1u-1","status":200,"reason":""}]`, "GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster})
	// A base that ends in a query or a fragment would move the path into it, and the server would see the base's.
	for _, end := range []string{"?q=", "?", "#", "/?"} {
		if _, err := run("api", "POST", "/x", "--url", f.URL+pose+end, "-d", home, "-y"); err == nil || !strings.Contains(err.Error(), "has a query") {
			t.Fatal(end, err)
		}
	}
	// A base may end in the path, or in a part of it.
	for base, path := range map[string]string{pose: "/", crds + "robots": "/pose", pose + "/x": "/.."} {
		if _, err := run("api", "POST", path, "--url", f.URL+base, "-d", home, "-y"); err != errMotion {
			t.Fatal(base, path, err)
		}
	}
	for _, path := range []string{"x", "http://elsewhere/x", "//elsewhere/x"} {
		if _, err := run("api", "GET", path); err == nil || !strings.Contains(err.Error(), "not a path of the API") {
			t.Fatal(path, err)
		}
	}
	if _, err := run("api", "PUT", pose, "-y"); err != errMotion {
		t.Fatal("without a body", err)
	}
	if _, err := run("api", "POST", pose, "-d", `{"action":"roll_call"}`, "-y"); err != errMotion {
		t.Fatal("roll call motion must be started from the console", err)
	}
	for _, path := range []string{pose + "?namespace=a", pose + "/", crds + "robots%2Fpose", crds + "robots/p%6Fse", crds + "robots/x/../pose"} {
		if _, err := run("api", "POST", path, "-d", home, "-y"); err != errMotion {
			t.Fatal(path, err)
		}
	}
	if _, err := run("api", "post", pose, "--content-type", "text/plain", "-y", "-d", `{"action":"stop","Action":"home"}`); err != errMotion {
		t.Fatal("a body that names the action twice was sent", err)
	}
	want(t, f.sent(), []string{})
	if out, err := run("robot", "stop-move", "s1u-1"); err != nil || !strings.Contains(out, "s1u-1: stopped") {
		t.Fatal(out, err)
	}
	// Of a body that names it twice, what was judged is what is sent.
	if _, err := run("api", "post", pose, "--content-type", "text/plain", "-y", "-d", `{"action":"home","Action":"stop"}`); err != nil {
		t.Fatal(err)
	}
	want(t, strings.Join(f.sent(), "\n"), "POST "+pose+` {"action":"stop","robots":[{"namespace":"agent-a","name":"s1u-1"}]}`+"\n"+"POST "+pose+` {"action":"stop","robots":null}`)
}

func TestStopMoveIsOneRequest(t *testing.T) {
	f := console(t, map[string]any{"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster, "POST " + crds + "robots/pose": `[{"namespace":"agent-a","name":"s1u-1","status":200,"reason":""}]`})
	// A name that is none keeps no robot from being stopped.
	if _, err := run("robot", "stop-move", "gone", "s1u-1"); err == nil || !strings.Contains(err.Error(), "named gone") {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{"POST " + crds + `robots/pose {"action":"stop","robots":[{"namespace":"agent-a","name":"s1u-1"}]}`})
	// Without the clusters a robot is stopped all the same.
	delete(f.answers, "GET /api/v1/clusters")
	if out, err := run("robot", "stop-move", "s1u-1"); err != nil || !strings.Contains(out, "s1u-1: stopped") {
		t.Fatal(out, err)
	}
	// With the namespace nothing is read first.
	f.asked = nil
	f.answers["POST "+crds+"robots/pose"] = `[{"namespace":"b","name":"r1","status":200,"reason":""},{"namespace":"b","name":"r2","status":502,"reason":"unconfirmed: HTTP 503"}]`
	if out, err := run("robot", "stop-move", "r1", "r2", "--namespace", "b"); err == nil || !strings.Contains(out, "r1: stopped") || !strings.Contains(err.Error(), "emergency stop: r2: HTTP 502: unconfirmed") {
		t.Fatal(out, err)
	}
	want(t, f.asked, []string{"POST " + crds + `robots/pose {"action":"stop","robots":[{"namespace":"b","name":"r1"},{"namespace":"b","name":"r2"}]}`})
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
	// The two are asked for at once, in either order.
	want(t, slices.Sorted(slices.Values(f.sent())), []string{`PATCH ` + crds + `jobs/smoke-1 {"spec":{"suspended":true}}`, `PATCH ` + crds + `jobs/smoke-2 {"spec":{"suspended":true}}`})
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
		"PUT " + node1 + "/robot-call": `{}`, "PUT " + node1 + "/robot-call-mute": `{}`,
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
		{"node", "annotate", "s1u-1", "rlark.io/city=shenzhen", "rlark.io/gpu-model-", "-y"},
		{"job", "set-tags", "j", "team=a,b", "kind=test", "-y"},
		{"machine", "admit", "m1=336", "m2", "--cluster-id", "a", "-y"},
		{"domain", "create", "d"},
		{"registry", "create", "--name", "r", "--clusters", "a,b", "--mode", "Selected", "-d", "registry: host:5000", "--password-file", password, "-y"},
		{"task", "delete", "t", "--namespace", "agent-a", "-y"},
		{"storage", "rm", "s", "a b/c.txt", "-y"},
		{"robot", "call", "s1u-1", "--active=true", "-y"},
		{"robot", "call-mute", "s1u-1", "--muted=false", "-y"},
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
		`PUT ` + node1 + `/robot-call?namespace=agent-a {"active":true}`,
		`PUT ` + node1 + `/robot-call-mute?namespace=agent-a {"muted":false}`,
	}, "\n"))
	// A password that is nowhere is not asked of a program.
	if _, err := run("registry", "create", "--name", "r", "--registry", "x"); err == nil || !strings.Contains(err.Error(), "--password-file") {
		t.Fatal(err)
	}
}

// The Gateway takes no cluster_id and the station operator no resource_version; each refuses a field it does not know.
func TestMachineRestartIsOfTheAdministratorOrTheStationOperator(t *testing.T) {
	f := console(t, map[string]any{"POST " + node1 + "/machine-restart": `{}`})
	for _, own := range []string{"--resource-version=7", "--cluster-id=a"} {
		if _, err := run("robot", "machine-restart", "s1u-1", "--namespace=agent-a", "--node-uid=uid-1", "--request-id=r", own, "-y"); err != nil {
			t.Fatal(own, err)
		}
	}
	want(t, strings.Join(f.sent(), "\n"), "POST "+node1+`/machine-restart?namespace=agent-a {"node_uid":"uid-1","request_id":"r","resource_version":"7"}`+"\n"+
		"POST "+node1+`/machine-restart?namespace=agent-a {"cluster_id":"a","node_uid":"uid-1","request_id":"r"}`)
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

func TestOneTimeAnswersAreNotAskedForWithoutTheirFile(t *testing.T) {
	f := console(t, map[string]any{"POST /api/v1/service-accounts/fleet/token": `{"token":"rlsa.secret"}`})
	dir := t.TempDir()
	there := filepath.Join(dir, "there")
	if err := os.WriteFile(there, []byte("earlier"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, out := range []string{there, filepath.Join(dir, "absent", "token")} {
		for _, args := range [][]string{{"serviceaccount", "rotate", "fleet"}, {"api", "POST", "/api/v1/service-accounts/fleet/token"}} {
			if _, err := run(append(args, "--yes", "--out", out)...); err == nil {
				t.Fatal(args, out)
			}
		}
	}
	want(t, f.sent(), []string{})
	if data, _ := os.ReadFile(there); string(data) != "earlier" {
		t.Fatal(string(data))
	}
	// A refusal leaves no file behind.
	if _, err := run("serviceaccount", "rotate", "absent", "--yes", "--out", filepath.Join(dir, "refused")); err == nil {
		t.Fatal("the refusal was lost")
	}
	if _, err := os.Stat(filepath.Join(dir, "refused")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestSelectRefusesWhatItDoesNotUnderstand(t *testing.T) {
	f := console(t, map[string]any{"GET " + crds + "jobs": `{"items":[{"metadata":{"name":"a"},"status":{"phase":"Running"}},{"metadata":{"name":"b"},"status":{"phase":"Failed"}}]}`})
	for _, malformed := range []string{"status.phase!Running", "status.phase!", "status.phase", "=Running", "metadata.name~", "status.phase != Failed", "status.phase!= Failed", " status.phase=Running"} {
		if _, err := run("job", "delete", "--select", malformed, "--yes"); err == nil || !strings.Contains(err.Error(), "is not <path>=<value>") {
			t.Fatal(malformed, err)
		}
	}
	want(t, f.sent(), []string{})
}

func TestAnOutThatIsEmptyPrintsNothing(t *testing.T) {
	f := console(t, map[string]any{"POST /api/v1/service-accounts/fleet/token": `{"token":"rlsa.secret"}`})
	for _, args := range [][]string{{"serviceaccount", "rotate", "fleet"}, {"api", "POST", "/api/v1/service-accounts/fleet/token"}} {
		if printed, err := run(append(args, "--yes", "--out", "")...); err == nil || printed != "" {
			t.Fatal(args, printed, err)
		}
	}
	want(t, f.sent(), []string{})
}

func TestOneTimeAnswersAreNotAskedForWithoutRoom(t *testing.T) {
	f := console(t, map[string]any{"POST /api/v1/service-accounts/fleet/token": `{"token":"rlsa.secret"}`})
	out := filepath.Join(t.TempDir(), "token")
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &syscall.Rlimit{Cur: 0, Max: limit.Max}); err != nil {
		t.Fatal(err)
	}
	var errs []error
	for _, args := range [][]string{{"serviceaccount", "rotate", "fleet"}, {"api", "POST", "/api/v1/service-accounts/fleet/token"}} {
		_, err := run(append(args, "--yes", "--out", out)...)
		errs = append(errs, err)
	}
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		t.Fatal(err)
	}
	if errs[0] == nil || errs[1] == nil {
		t.Fatal(errs)
	}
	want(t, f.sent(), []string{})
	// With room again the same command does it, and the room reserved is not part of the answer.
	if _, err := run("serviceaccount", "rotate", "fleet", "--yes", "--out", out); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(out)
	want(t, string(data), "{\n  \"token\": \"rlsa.secret\"\n}\n")
}

func TestSelectActsOnNothingByAPathNoRowHas(t *testing.T) {
	f := console(t, map[string]any{
		"GET " + crds + "jobs":      `{"items":[{"metadata":{"name":"a"},"status":{"phase":"Running"}},{"metadata":{"name":"b"},"status":{"phase":"Failed"}}]}`,
		"DELETE " + crds + "jobs/a": `{}`, "DELETE " + crds + "jobs/b": `{}`,
	})
	for _, typo := range []string{"stauts.phase!=Running", "stauts.phase="} {
		if _, err := run("job", "delete", "--select", typo, "--yes"); err == nil || !strings.Contains(err.Error(), "stauts.phase") {
			t.Fatal(typo, err)
		}
	}
	want(t, f.sent(), []string{})
	// A column of the list may be empty in every row.
	if _, err := run("job", "delete", "--select", "spec.suspended!=true", "--select", "status.phase=Failed", "--yes"); err != nil {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{"DELETE " + crds + "jobs/b"})
}

func TestWhatIsAskedAboutIsTheCommand(t *testing.T) {
	console(t, map[string]any{})
	for _, command := range []string{"cluster delete c1", "addon remove c1 x", "secret update hf -d {}"} {
		asked := strings.Split(question(t, strings.Fields(command)...), "\n")
		command, _, _ = strings.Cut(command, " -d")
		want(t, asked[1], "  "+command)
	}
}

// everyOperation is each operation by its command, "<group> <verb>".
func everyOperation() iter.Seq2[string, operation] {
	return func(yield func(string, operation) bool) {
		for _, group := range groups() {
			for _, op := range group.operations {
				if !yield(group.name+" "+op.verb, op) {
					return
				}
			}
		}
	}
}

// unasked are the operations that act without asking, all of them.
var unasked = []string{
	"job start", "workflow start", "robot claim", "provision create-by-code",
	"robot roll-call-status", "robot stop-roll-call",
	"network scan", "storage create", "domain create", "sshkey add", "secret create", "user create",
}

// commandLine is an operation's command with everything it requires.
func commandLine(use string, op operation, file string) []string {
	args := append(strings.Fields(use), op.arguments.names...)
	if op.body.filling != nil {
		args = append(args, "k=1")
		if use == "node taint" {
			args[len(args)-1] = "k=1:NoSchedule"
		}
	}
	for _, p := range slices.Concat(op.query, op.body.fields) {
		if p.required {
			value := "x"
			if p.kind == boolField {
				value = "true"
			}
			args = append(args, "--"+p.flag(), value)
		}
	}
	for _, p := range op.body.secrets {
		args = append(args, "--"+p.fileFlag(), file)
	}
	if op.body.whole {
		args = append(args, "-d", `{"k":1}`)
	}
	if op.body.everyCluster != "" {
		args = append(args, "--all")
	}
	if op.answer.kind == sealedAnswer {
		args = append(args, "--out", file+".out")
	}
	return args
}

func TestEveryOperationThatIsNotAGetAsks(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("hush"), 0o600); err != nil {
		t.Fatal(err)
	}
	var exempt []string
	for use, op := range everyOperation() {
		if op.unasked != "" {
			exempt = append(exempt, use)
		}
		if op.method == "GET" || op.unasked != "" {
			continue
		}
		f := console(t, map[string]any{"GET /api/v1/clusters": oneCluster})
		args := commandLine(use, op, file)
		asked := question(t, args...)
		if !strings.Contains(asked, op.short) || !strings.Contains(asked, use) || strings.Contains(asked, "hush") {
			t.Error(args, asked)
		}
		want(t, f.sent(), []string{})
	}
	slices.Sort(exempt)
	want(t, exempt, slices.Sorted(slices.Values(unasked)))
}

func TestTheQuestionSaysWhatIsChanged(t *testing.T) {
	f := console(t, map[string]any{"GET /api/v1/clusters": twoClusters, "POST /api/v1/upgrade-jobs": `{}`})
	for command, says := range map[string][]string{
		"upgrade create --image i@sha --all":                         {`"clusterNames":["a","b"]`, `"image":"i@sha"`},
		"upgrade create --image i@sha --cluster-names b":             {`"clusterNames":["b"]`},
		"cluster node-agents a --enabled=false":                      {"node-agents a", `{"enabled":false}`, "removes every node agent"},
		"node label n rlark.io/enabled-":                             {"node label n", `{"labels":{"rlark.io/enabled":null}}`},
		"robot mark r1 r2 --mark repair":                             {"robot mark r1", "robot mark r2", `"mark":"repair"`},
		"robot pose r1 --desired home":                               {"robot pose r1", `{"desired":"home"}`, "the robot moves by itself"},
		"robot release r1 --holder h --force true":                   {"robot release r1 --holder h --force true"},
		`storage update cls --type ks3 -d {"name":"other"}`:          {"storage update cls", `"name":"other"`},
		`secret update hf -d {"clusters":["a"],"data":{"k":"hush"}}`: {`"clusters":["a"]`, `"data":"(not shown)"`},
		"api DELETE /api/v1/x -q namespace=a":                        {"DELETE /api/v1/x?namespace=a"},
	} {
		asked := question(t, strings.Fields(command)...)
		for _, part := range says {
			if !strings.Contains(asked, part) {
				t.Errorf("%s does not say %s:\n%s", command, part, asked)
			}
		}
	}
	want(t, f.sent(), []string{})
	// The clusters asked about are the ones sent, not whatever there is then.
	if _, err := run("upgrade", "create", "--image", "i", "--all", "-y"); err != nil || !strings.Contains(f.sent()[0], `"clusterNames":["a","b"]`) {
		t.Fatal(f.sent(), err)
	}
}

func TestAnUpgradeOfNoNamedClusterIsRefused(t *testing.T) {
	f := console(t, map[string]any{"GET /api/v1/clusters": `{"data":[]}`, "POST /api/v1/upgrade-jobs": `{}`})
	for _, more := range [][]string{{}, {"--cluster-names", ""}, {"--cluster-names", ","}, {"-d", `{"spec":{"clusterNames":[]}}`}, {"-d", `{"spec":{"clusterSelector":{}}}`}, {"--cluster-names", "a", "--all"}, {"--all"}} {
		if _, err := run(append([]string{"upgrade", "create", "--image", "i", "-y"}, more...)...); err == nil || !strings.Contains(err.Error(), "clusters") {
			t.Error(more, err)
		}
	}
	want(t, f.sent(), []string{})
}

func TestTheBodyIsOfTheObjectAskedAbout(t *testing.T) {
	f := console(t, map[string]any{})
	for _, args := range [][]string{
		{"admission", "clear", "nodeA", "--cluster-id", "a", "-d", `{"node_name":"nodeB"}`},
		{"admission", "clear", "nodeA", "--cluster-id", "a", "-d", `{"action":"Join"}`},
		{"sshkey", "add", "alice", "-d", `{"user":"bob","public_key":"k"}`},
		{"domain", "create", "d", "-d", `{"metadata":{"name":"e"}}`},
		{"domain", "create", "d", "-d", `{"metadata":null}`},
	} {
		if _, err := run(append(args, "-y")...); err == nil || !strings.Contains(err.Error(), "is not what the command says") {
			t.Error(args, err)
		}
	}
	want(t, f.sent(), []string{})
	// What the command makes up may be given.
	f.answers["POST /api/v1/station/machines/m/rejoin"] = `{}`
	if _, err := run("machine", "rejoin", "m", "--cluster-id", "a", "--request-id", "again", "-y"); err != nil {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{`POST /api/v1/station/machines/m/rejoin {"cluster_id":"a","request_id":"again"}`})
}

func TestOnlyTheWholeAnswerYesIsYes(t *testing.T) {
	f := console(t, map[string]any{"PATCH " + crds + "jobs/j1": `{}`})
	stdin := os.Stdin
	defer func() { os.Stdin = stdin }()
	for answer, done := range map[string]int{"yes but not j2\n": 0, "y\n": 0, "\n": 0, "yes\n": 1} {
		terminal, tty, err := pty.Open()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdin = tty
		_, _ = terminal.WriteString(answer)
		if _, err := run("job", "stop", "j1"); (err == nil) != (done == 1) || len(f.sent()) != done {
			t.Error(answer, f.sent(), err)
		}
		f.asked = nil
		_ = terminal.Close()
		_ = tty.Close()
	}
}

func TestUploadsOfOneKeyAreRefused(t *testing.T) {
	f := console(t, map[string]any{})
	if _, err := run("storage", "upload", "s", "d1/m.pt", "d2/m.pt", "--prefix", "p/", "-y"); err == nil || !strings.Contains(err.Error(), "d1/m.pt and d2/m.pt would both be p/m.pt") {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{})
}

func TestDiscoveryIsTakenAwayByOffOnly(t *testing.T) {
	f := console(t, map[string]any{"GET " + siteNetwork: `{"resourceVersion":"5"}`, "PUT " + siteNetwork + "/sites/s1/discovery": `{}`})
	for _, empty := range [][]string{{"-d", ""}, {"-f", ""}, {"--off=false"}} {
		if _, err := run(append([]string{"network", "discovery", "s1", "--yes"}, empty...)...); err == nil {
			t.Fatal(empty)
		}
	}
	want(t, f.sent(), []string{})
}

func TestAnEmptyBodyIsRefused(t *testing.T) {
	f := console(t, map[string]any{"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster})
	for _, command := range []string{"network set-spec", "job create", "node patch s1u-1", "secret update hf", "user update u1 --display-name x --role user"} {
		for _, flag := range []string{"--data", "--file"} {
			if _, err := run(append(strings.Fields(command), flag, "", "--yes")...); err == nil || !strings.Contains(err.Error(), "the body is empty") {
				t.Fatal(command, flag, err)
			}
		}
	}
	want(t, f.sent(), []string{})
}

func TestSSHKeyIsFoundAgainAfterTheYes(t *testing.T) {
	f := console(t, map[string]any{
		"GET /api/v1/ssh-user-keys": in(
			`[{"index":0,"user":"alex","public_key":"ssh-ed25519 AAAA"},{"index":1,"user":"alex","public_key":"ssh-ed25519 BBBB"},{"index":2,"user":"alex","public_key":"ssh-ed25519 CCCC"}]`,
			`[{"index":0,"user":"alex","public_key":"ssh-ed25519 BBBB"},{"index":1,"user":"alex","public_key":"ssh-ed25519 CCCC"}]`),
		"DELETE /api/v1/ssh-user-keys/0": `{}`, "DELETE /api/v1/ssh-user-keys/1": `{}`,
	})
	if _, err := run("sshkey", "delete", "alex", "ssh-ed25519 BBBB", "-y"); err != nil {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{"DELETE /api/v1/ssh-user-keys/0?user=alex"})
}

func TestAddonIsReadAgainAfterTheYes(t *testing.T) {
	f := console(t, map[string]any{
		"GET /api/v1/clusters/a/addons/x": in(
			`{"data":{"spec":{"addonName":"x","version":"1","values":{"k":"v","l":"m"}}}}`,
			`{"data":{"spec":{"addonName":"x","version":"2","values":{"k":"theirs","l":"m"}}}}`),
		"PUT /api/v1/clusters/a/addons/x": `{}`,
	})
	if _, err := run("addon", "configure", "a", "x", "--values", "l=n", "-y"); err != nil {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{`PUT /api/v1/clusters/a/addons/x {"addonName":"x","values":{"k":"theirs","l":"n"},"version":"2"}`})
}

func TestAFailureDoesNotKeepTheOthersFromBeingDone(t *testing.T) {
	uploads := 0
	f := console(t, map[string]any{
		"PATCH " + crds + "jobs/b":      `{}`,
		"GET " + crds + "jobs/b":        `{"status":{"phase":"Stopped"}}`,
		"POST " + crds + "jobs/b/start": `{}`,
		"POST /api/v1/storage/storageclass/s/upload": func(w http.ResponseWriter, _ *http.Request) {
			if uploads++; uploads == 1 {
				w.WriteHeader(http.StatusForbidden)
			}
		},
	})
	out, err := run("job", "clean-start", "a", "b", "c", "--yes")
	if err == nil || !strings.Contains(out, "started b") || !strings.Contains(err.Error(), "a: HTTP 404") || !strings.Contains(err.Error(), "c: HTTP 404") {
		t.Fatal(out, err)
	}
	f.asked = nil
	if _, err := run("job", "wait", "a", "b", "--until", "Stopped", "--timeout", "20ms"); err == nil || !strings.Contains(err.Error(), "a: ") || !slices.Contains(f.asked, "GET "+crds+"jobs/b") {
		t.Fatal(f.asked, err)
	}
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	for _, name := range []string{one, two} {
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err = run("storage", "upload", "s", one, filepath.Join(dir, "absent"), two, "-y")
	if err == nil || !strings.Contains(err.Error(), one) || !strings.Contains(err.Error(), "absent") || !strings.Contains(out, "uploaded two") {
		t.Fatal(out, err)
	}
}

func TestApiAsksBeforeWhatIsNotAGet(t *testing.T) {
	f := console(t, map[string]any{"POST /api/v1/clusters/c/delete": `{}`, "GET /api/v1/clusters": `{}`})
	if asked := question(t, "api", "POST", "/api/v1/clusters/c/delete"); !strings.Contains(asked, "POST /api/v1/clusters/c/delete") {
		t.Fatal(asked)
	}
	question(t, "api", "PUT", crds+"robots/power", "-d", `{"desired":"off","robots":[]}`)
	question(t, "api", "PATCH", crds+"jobs/j", "-d", `{}`)
	want(t, f.sent(), []string{})
	if _, err := run("api", "GET", "/api/v1/clusters"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("api", "POST", "/api/v1/clusters/c/delete", "-y"); err != nil {
		t.Fatal(err)
	}
	bodyFile := filepath.Join(t.TempDir(), "body.yaml")
	if err := os.WriteFile(bodyFile, []byte("from: file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("api", "POST", "/api/v1/clusters/c/delete", "-d", "@"+bodyFile, "-y"); err != nil {
		t.Fatal(err)
	}
	if _, err := runWith("from: stdin\n", "api", "POST", "/api/v1/clusters/c/delete", "-d", "@-", "-y"); err != nil {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{
		"POST /api/v1/clusters/c/delete",
		`POST /api/v1/clusters/c/delete {"from":"file"}`,
		`POST /api/v1/clusters/c/delete {"from":"stdin"}`,
	})
}

func TestWhatIsAskedAboutHasItsName(t *testing.T) {
	console(t, map[string]any{
		"GET /api/iam/users":           `{"users":[{"id":"u_1","username":"bo"}]}`,
		"GET /api/v1/image-registries": `{"data":[{"id":"r_1","name":"office"}]}`,
		"GET /api/v1/secrets":          `{"data":[{"name":"hf","description":"d"}]}`,
	})
	for _, test := range [][]string{{"user", "username=bo", "user delete u_1 bo"}, {"registry", "name=office", "registry delete r_1 office"}, {"secret", "name=hf", "secret delete hf d"}} {
		if asked := question(t, test[0], "delete", "--select", test[1]); !strings.Contains(asked, test[2]) {
			t.Fatal(asked)
		}
	}
}

// The sign-in service in front of the Gateway refuses an address with %2F anywhere in it, and one that ends with a slash.
func TestQueriesKeepTheirSlashes(t *testing.T) {
	f := console(t, map[string]any{"GET " + crds + "tasks": `{"items":[]}`, "GET /api/v1/storage/storageclass/s/list": `{"objects":[]}`})
	for _, args := range [][]string{{"task", "list", "--label-selector", "rlinf.io/job=j"}, {"storage", "ls", "s", "--prefix", "models/"}} {
		if _, err := run(args...); err != nil {
			t.Fatal(err)
		}
	}
	want(t, f.asked, []string{"GET " + crds + "tasks?labelSelector=rlinf.io/job%3Dj", "GET /api/v1/storage/storageclass/s/list?prefix=models/&"})
}

func TestPagesOfAListWithoutAQuery(t *testing.T) {
	console(t, map[string]any{"GET " + nodes: func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("continue") == "" {
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"n1","namespace":"a"}}],"continue":"2"}`)
			return
		}
		_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"n2","namespace":"a"}}]}`)
	}, "GET /api/v1/clusters": `{"data":[]}`, "PATCH " + nodes + "/n2": `{}`})
	if _, err := run("node", "cordon", "n2", "-y"); err != nil {
		t.Fatal(err)
	}
}

// The Gateway's measured paths know no offset, and a storage listing's page is its maxKeys.
func TestPagesByCursorAndMaxKeys(t *testing.T) {
	f := console(t, map[string]any{"GET /api/v1/network/paths": func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("cursor") == "" {
			_, _ = io.WriteString(w, `{"items":[{"id":"p1"},{"id":"p2"}],"nextCursor":"c","total":3}`)
			return
		}
		_, _ = io.WriteString(w, `{"items":[{"id":"p3"}],"nextCursor":null,"total":3}`)
	}, "GET /api/v1/storage/storageclass/s/list": `{"objects":[{"key":"a"}],"is_truncated":true,"next_marker":"a"}`,
		"GET /api/v1/network/paths/p1/samples": `{"pathId":"p1","points":[{"windowStart":"t1","windowEnd":"t2","business":null,"probe":{"rttMs":3}}]}`})
	for _, asked := range []struct{ command, rows string }{
		{"network paths", "ID p1 p2 p3"}, {"network paths --cursor c", "ID p3"}, {"storage ls s --max-keys 1", "KEY SIZE MODIFIED a - -"},
		{"network path-samples p1", `START END BUSINESS PROBE t1 t2 - {"rttMs":3}`},
	} {
		out, err := run(strings.Fields(asked.command)...)
		if err != nil {
			t.Fatal(asked.command, err)
		}
		want(t, strings.Join(strings.Fields(out), " "), asked.rows)
	}
	want(t, len(f.asked), 5)
}

// A hole of a path or an argument of a body that the command line does not name would only show when the command runs.
func TestEveryOperationNamesItsArguments(t *testing.T) {
	for use, op := range everyOperation() {
		if address := op.address(op.arguments.names); strings.ContainsAny(address, "{}") {
			t.Error(use, address)
		}
		if op.body.own != nil {
			op.body.own(op.arguments.names)
		}
	}
}

// The Gateway refuses selectors of the Nodes it puts together from all clusters.
func TestNodeListsHaveNoSelectorFlags(t *testing.T) {
	for use, op := range everyOperation() {
		selects := func(p parameter) bool { return strings.Contains(p.path, "Selector") }
		if op.path == nodes && op.method == "GET" && slices.ContainsFunc(op.query, selects) {
			t.Error(use, op.query)
		}
	}
}

// A retry is answered with the record as it stopped; it is written to when the retry has begun.
func TestWaitOfARetryIsOfTheRetry(t *testing.T) {
	record := func(version, phase string) string {
		return `{"data":{"metadata":{"name":"r","resourceVersion":"` + version + `"},"status":{"phase":"` + phase + `"}}}`
	}
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("pw"), 0o600); err != nil {
		t.Fatal(err)
	}
	for group, path := range map[string]string{"join": "/api/v1/station/node-joins/r", "provision": "/api/v1/cluster-provisions/r"} {
		f := console(t, map[string]any{"POST " + path + "/retry": record("5", "Failed"),
			"GET " + path: in(record("5", "Failed"), record("6", "Running"), record("7", "Succeeded"))})
		retry := []string{group, "retry", "r", "--user", "u", "--password-file", password, "--wait", "-y"}
		if _, err := run(retry...); err != nil {
			t.Fatal(group, err)
		}
		f.answers["GET "+path] = in(record("5", "Failed"), record("7", "Failed"))
		if _, err := run(retry...); err == nil || !strings.Contains(err.Error(), "it is Failed") {
			t.Fatal(group, err)
		}
	}
}

// A restart of a running Job raises no generation: its Tasks say whose status the Job's is.
func TestWaitOfARestartIsOfTheNewTasks(t *testing.T) {
	restarted := ""
	job := func(phase string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"metadata":{"name":"j","annotations":{"rlark.io/restarted-at":"%s"}},"status":{"phase":"%s","tasks":[{"name":"env","phase":"%s"}]}}`, restarted, phase, phase)
		}
	}
	f := console(t, map[string]any{"PATCH " + crds + "jobs/j": func(_ http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		restarted = text(decode(data), "metadata.annotations[rlark.io/restarted-at]")
	}, "GET " + crds + "jobs/j": job("Running")})
	// The status is the ended Tasks' until the new ones report, and the Tasks go and come meanwhile.
	tasks := func(list ...string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, strings.ReplaceAll(list[0], "NOW", restarted))
			if len(list) > 1 {
				list = list[1:]
			}
		}
	}
	old := `{"items":[{"metadata":{"name":"j-env","annotations":{"rlark.io/restarted-at":"before"}},"status":{"phase":"Running"}}]}`
	created := `{"items":[{"metadata":{"name":"j-env","annotations":{"rlark.io/restarted-at":"NOW"}}}]}`
	became := func(phase string) string {
		return strings.Replace(created, `}}]`, `},"status":{"phase":"`+phase+`"}}]`, 1)
	}
	f.answers["GET "+crds+"tasks"] = tasks(old, `{"items":[]}`, created, became("Running"))
	if _, err := run("job", "restart", "j", "--yes", "--wait"); err != nil {
		t.Fatal(err)
	}
	want(t, slices.ContainsFunc(f.asked, func(asked string) bool { return asked == "GET "+crds+"tasks?labelSelector=rlinf.io/job%3Dj" }), true)
	f.answers["GET "+crds+"tasks"] = tasks(old, created, became("Failed"))
	reads := 0
	f.answers["GET "+crds+"jobs/j"] = func(w http.ResponseWriter, r *http.Request) {
		if reads++; reads < 4 {
			job("Running")(w, r)
			return
		}
		job("Failed")(w, r)
	}
	if _, err := run("job", "restart", "j", "--yes", "--wait"); err == nil || !strings.Contains(err.Error(), "it is Failed") {
		t.Fatal(err)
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

// A worker may write one line twice in what the log store takes for one moment; a later read finds both again, and the
// third that came late.
func TestJobLogsFollowPrintsEachLineOnce(t *testing.T) {
	line := `{"timestamp":"2026-12-01T00:00:01Z","line":"same","labels":{"pod":"w"}}`
	console(t, map[string]any{"GET " + crds + "jobs/j/logs": in(`{"entries":[`+line+","+line+`]}`, `{"entries":[`+line+","+line+","+line+`]}`)})
	c, err := (&target{}).client()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetContext(t.Context())
	printer := newLogPrinter(cmd, false)
	for i, lines := range []int{2, 3, 3} {
		if _, err := printer.read(c, jobPath("j")+"/logs", url.Values{}); err != nil {
			t.Fatal(err)
		}
		if got := strings.Count(out.String(), "same"); got != lines {
			t.Fatalf("read %d: %d lines, not %d", i, got, lines)
		}
	}
}

func TestJobLogsFollowPrintsNothingFromBeforeItsStart(t *testing.T) {
	console(t, map[string]any{"GET " + crds + "jobs/j/logs": `{"entries":[{"timestamp":"2026-12-01T00:00:20Z","line":"new","labels":{"pod":"w"}}]}`})
	c, err := (&target{}).client()
	if err != nil {
		t.Fatal(err)
	}
	cmd := &cobra.Command{}
	cmd.SetOut(io.Discard)
	cmd.SetContext(t.Context())
	printer := newLogPrinter(cmd, false)
	for from, next := range map[string]string{"2026-12-01T00:00:10Z": "2026-12-01T00:00:10Z", "2026-11-30T00:00:00Z": "2026-11-30T23:59:50Z"} {
		got, err := printer.read(c, jobPath("j")+"/logs", url.Values{"from": {from}})
		if err != nil {
			t.Fatal(err)
		}
		want(t, got, next)
	}
}

// A Pod's own log is read whole each time: its last 1000 lines, which may all be one line, or why it cannot be read.
func TestJobLogsFollowPrintsAPodsOwnLinesOnce(t *testing.T) {
	waiting := strings.Repeat("waiting for data\n", 400)
	pod := func(log string) string {
		data, _ := json.Marshal(map[string]any{"pods": []any{map[string]string{"podName": "w", "logs": log}}})
		return string(data)
	}
	refused := "error fetching logs: call server proxy: EOF"
	steps := []struct{ log, printed string }{
		{"begin\n" + waiting, "begin\n" + waiting},
		{"begin\n" + waiting, ""},
		{"begin\n" + waiting + "waiting for data\n", "waiting for data\n"},
		{refused, refused + "\n"},
		{refused, ""},
		{waiting + "waiting for data\nready\n", "ready\n"},
		{"ready\ndone\n", "done\n"},
	}
	var answers []string
	for _, step := range steps {
		answers = append(answers, pod(step.log))
	}
	console(t, map[string]any{"GET " + crds + "jobs/j/logs": in(answers...)})
	c, err := (&target{}).client()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	cmd.SetContext(t.Context())
	printer := newLogPrinter(cmd, false)
	for i, step := range steps {
		out.Reset()
		if _, err := printer.read(c, jobPath("j")+"/logs", url.Values{}); err != nil {
			t.Fatal(err)
		}
		if got := strings.ReplaceAll(out.String(), "[w] ", ""); got != step.printed {
			t.Fatalf("read %d printed %d bytes, not %d:\n%.200s", i, len(got), len(step.printed), got)
		}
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
		_, _ = io.WriteString(w, `{"entries":[`+entry(2, "two")+","+entry(2, "two")+`]}`)
	}, "GET " + crds + "jobs/k/logs": `{"pods":[{"podName":"w","taskName":"k-env","logs":"a\nb\n"}]}`})
	out, err := run("job", "logs", "j")
	want(t, out, "2026-12-01T00:00:01Z [w] one\n2026-12-01T00:00:02Z [w] two\n2026-12-01T00:00:02Z [w] two\n")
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
	list := func(label string) string {
		return `{"items":[{"metadata":{"name":"s1u-1","namespace":"agent-a","labels":{"rlark.io/power-state":"` + label + `","rlark.io/power-desired":"ready"},"annotations":{"rlark.io/power":"{\"waiting\":\"the driver stops\"}"}}}]}`
	}
	f := console(t, map[string]any{"GET " + nodes: in(list("ready"), list("ready"), list("off")), "GET /api/v1/clusters": oneCluster,
		"PUT " + crds + "robots/power": `[{"namespace":"agent-a","name":"s1u-1","status":200,"reason":""}]`})
	out, err := run("robot", "power", "off", "s1u-1", "--yes")
	if err != nil || !strings.Contains(out, "the driver stops") || !strings.Contains(out, "is off") {
		t.Fatal(out, err)
	}
	want(t, f.sent(), []string{"PUT " + crds + `robots/power {"desired":"off","robots":[{"namespace":"agent-a","name":"s1u-1"}]}`})
	// A read that fails on the way says nothing of the robot.
	reads := 0
	f.answers["GET "+nodes] = func(w http.ResponseWriter, _ *http.Request) {
		if reads++; reads == 2 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = io.WriteString(w, list(map[bool]string{true: "off", false: "ready"}[reads > 2]))
	}
	if _, err := run("robot", "power", "off", "s1u-1", "--yes"); err != nil {
		t.Fatal(err)
	}
	// What was not accepted is said at once: nothing is waited for.
	f.answers["GET "+nodes] = in(list("ready"), list("ready"), list("ready"), list("ready"))
	f.answers["PUT "+crds+"robots/power"] = `[{"namespace":"agent-a","name":"s1u-1","status":502,"reason":"x"}]`
	f.asked = nil
	if _, err := run("robot", "power", "off", "s1u-1", "--yes", "--timeout", "200ms"); err == nil || !strings.Contains(err.Error(), "HTTP 502: x") {
		t.Fatal(err)
	}
	want(t, f.asked[len(f.asked)-1], "PUT "+crds+`robots/power {"desired":"off","robots":[{"namespace":"agent-a","name":"s1u-1"}]}`)
	f.answers["PUT "+crds+"robots/power"] = `[{"namespace":"agent-a","name":"s1u-1","status":200,"reason":""}]`
	f.answers["GET "+nodes] = list("estop")
	if _, err := run("robot", "power", "on", "s1u-1", "--yes", "--timeout", "20ms"); err == nil || !strings.Contains(err.Error(), "it reports estop") {
		t.Fatal(err)
	}
}

func TestRobotPowerIsOneRequestForEachPower(t *testing.T) {
	var rows, refs, results []string
	for i := range 128 {
		name, desired := fmt.Sprintf("r%03d", i), "powered"
		if i == 0 {
			desired = "ready"
		} else {
			refs = append(refs, `{"namespace":"a","name":"`+name+`"}`)
		}
		rows = append(rows, `{"metadata":{"name":"`+name+`","namespace":"a","labels":{"rlark.io/robot-model":"s1u","rlark.io/power-state":"`+desired+`","rlark.io/power-desired":"`+desired+`"}}}`)
		results = append(results, `{"namespace":"a","name":"`+name+`","status":200,"reason":""}`)
	}
	results[5] = `{"namespace":"a","name":"r005","status":409,"reason":"superseded"}`
	f := console(t, map[string]any{"GET " + nodes: `{"items":[` + strings.Join(rows, ",") + `]}`, "GET /api/v1/clusters": `{"data":[]}`,
		"PUT " + crds + "robots/power": `[` + strings.Join(results, ",") + `]`})
	// One that is refused and one that is not found keep no other from being done.
	if _, err := run("robot", "power", "on", "--select", "metadata.name~r", "--yes"); err == nil || !strings.Contains(err.Error(), "r005: HTTP 409: superseded") {
		t.Fatal(err)
	}
	sent := f.sent()
	slices.Sort(sent)
	want(t, strings.Join(sent, "\n"), "PUT "+crds+`robots/power {"desired":"powered","robots":[`+strings.Join(refs, ",")+"]}\n"+
		"PUT "+crds+`robots/power {"desired":"ready","robots":[{"namespace":"a","name":"r000"}]}`)
	if _, err := run("robot", "power", "on", "gone", "r001", "--yes"); err == nil || !strings.Contains(err.Error(), "named gone") {
		t.Fatal(err)
	}
	want(t, f.sent()[2], "PUT "+crds+`robots/power {"desired":"powered","robots":[{"namespace":"a","name":"r001"}]}`)
}

func TestRobotPoseOfSeveralIsAskedForAtOnce(t *testing.T) {
	var rows []string
	for _, name := range []string{"r1", "r2", "r3"} {
		rows = append(rows, `{"metadata":{"name":"`+name+`","namespace":"a","labels":{"rlark.io/robot-model":"s1u"}}}`)
	}
	// Each answer waits until all three are asked; one after the other, the wait would run out.
	var asking sync.Mutex
	asked, all := 0, make(chan struct{})
	pose := func(w http.ResponseWriter, r *http.Request) {
		asking.Lock()
		if asked++; asked == 3 {
			close(all)
		}
		asking.Unlock()
		name := path.Base(path.Dir(r.URL.Path))
		select {
		case <-all:
		case <-time.After(5 * time.Second):
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"error":"asked one after the other"}`)
			return
		}
		if name == "r2" {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"not ready"}`)
			return
		}
		_, _ = io.WriteString(w, `{"metadata":{"name":"`+name+`"}}`)
	}
	console(t, map[string]any{"GET " + nodes: `{"items":[` + strings.Join(rows, ",") + `]}`, "GET /api/v1/clusters": `{"data":[]}`,
		"PUT " + nodes + "/r1/robot-pose": pose, "PUT " + nodes + "/r2/robot-pose": pose, "PUT " + nodes + "/r3/robot-pose": pose})
	// The one refused is named; each other says it is done.
	out, err := run("robot", "pose", "r1", "r2", "r3", "--desired", "home", "--yes")
	if err == nil || err.Error() != "r2: HTTP 409: not ready" || !strings.Contains(out, ": r1") || !strings.Contains(out, ": r3") || strings.Contains(out, ": r2") {
		t.Fatal(out, err)
	}
}

func TestRobotTakeoverWaitsUntilItChangedHands(t *testing.T) {
	machine := func(fields string) string {
		return `{"items":[{"node_name":"s1u-1","cluster_id":"a",` + fields + `}]}`
	}
	f := console(t, map[string]any{"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster, "PUT " + node1 + "/robot-holder": `{"holder":"rlark"}`,
		"GET /api/v1/station/machines": in(machine(`"holder":"vendor","phase":"Joined"`), machine(`"holder":"rlark","phase":"Admitted","join":{"stage":"Push"}`), machine(`"holder":"rlark","phase":"Joined"`)),
		"GET " + node1:                 in(`{"metadata":{"labels":{"rlark.io/robot-holder":"vendor"}}}`, `{"metadata":{"labels":{"rlark.io/robot-holder":"rlark"}}}`)})
	out, err := run("robot", "takeover", "--select", "metadata.name=s1u-1", "--yes")
	if err != nil || !strings.Contains(out, "Push") || !strings.Contains(out, "held by rlark") {
		t.Fatal(out, err)
	}
	want(t, f.sent(), []string{"PUT " + node1 + `/robot-holder?namespace=agent-a {"holder":"rlark"}`})
	stopped := machine(`"holder":"vendor","phase":"Admitted","operation":"join-1","problem":"Busy","message":"a Run holds it"`)
	f.answers["GET /api/v1/station/machines"] = in(machine(`"holder":"rlark","phase":"Joined","operation":"join-0"`), stopped)
	if _, err := run("robot", "return", "s1u-1", "--yes"); err == nil || !strings.Contains(err.Error(), "a Run holds it") {
		t.Fatal(err)
	}
	// Tried again, what stopped the first try is still there until the new one starts; that one may stop too.
	f.answers["GET "+node1] = `{"metadata":{"labels":{"rlark.io/robot-holder":"vendor"}}}`
	again := machine(`"holder":"vendor","phase":"Admitted","operation":"join-2","join":{"stage":"Hold"}`)
	f.answers["GET /api/v1/station/machines"] = in(stopped, stopped, again, machine(`"holder":"vendor","phase":"Joined","operation":"join-2"`))
	if out, err := run("robot", "return", "s1u-1", "--yes"); err != nil || !strings.Contains(out, "Hold") || !strings.Contains(out, "held by vendor") {
		t.Fatal(out, err)
	}
	f.answers["GET /api/v1/station/machines"] = in(stopped, stopped, machine(`"holder":"vendor","phase":"Admitted","operation":"join-2","problem":"Busy","message":"again"`))
	if _, err := run("robot", "return", "s1u-1", "--yes"); err == nil || !strings.Contains(err.Error(), "again") {
		t.Fatal(err)
	}
}

func TestRobotRebootIsOfTheVerifiedMachineOnce(t *testing.T) {
	node := func(uid, more string) string {
		return `{"metadata":{"name":"s1u-1","namespace":"agent-a","resourceVersion":"7"` + more + `},"status":{"kubernetesNodeUID":"` + uid + `"}}`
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
	f.answers["GET "+node1] = func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, node("uid-1", `,"annotations":{"rlark.io/restart-request-state":"{\"profile\":\"`+request+`\",\"failed\":\"refused, drift\"}"}`))
	}
	if out, err := run("robot", "reboot", "s1u-1", "--yes"); err == nil || !strings.Contains(out, "failed refused, drift") {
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
	if sent := f.sent(); len(sent) != 1 || !strings.HasPrefix(sent[0], `POST /api/v1/station/node-operations {"action":"Remove","cluster_id":"a","node_name":"s1u-1","node_uid":"uid-1","request_id":"remove-`) {
		t.Fatal(sent)
	}
	// What stops is said of a node RLark has no verified instance of too.
	for _, record := range []string{`"spec":{"nodeUID":"uid-1"},"status":{"node":{"state":"Conflict"}}`, `"spec":{"nodeUID":"uid-1","retired":true}`} {
		f.answers["GET /api/v1/station/stations"] = `{"items":[{"metadata":{"name":"s1u-1","namespace":"agent-a"},` + record + `}]}`
		if asked := question(t, "node", "remove", "s1u-1"); !strings.Contains(asked, "no verified instance") || !strings.Contains(asked, "stops j-env") {
			t.Fatal(asked)
		}
	}
}

const (
	twoNodes = `{"items":[{"metadata":{"name":"n1","namespace":"agent-a","labels":{"x":"bad","rlark.io/robot-model":"s1u","rlark.io/power-state":"off"}},"status":{"kubernetesNodeUID":"uid-a"}},` +
		`{"metadata":{"name":"n1","namespace":"agent-b","labels":{"rlark.io/robot-model":"s1u","rlark.io/power-state":"off"}},"status":{"kubernetesNodeUID":"uid-b"}}]}`
	twoClusters = `{"data":[{"id":"a","agentNamespace":"agent-a"},{"id":"b","agentNamespace":"agent-b"}]}`
)

// nodesOf answers as the Gateway: a namespace asked for is the list's.
func nodesOf(w http.ResponseWriter, r *http.Request) {
	answer := decode([]byte(twoNodes))
	rows := items(answer)
	if namespace := r.URL.Query().Get("namespace"); namespace != "" {
		rows = selected(rows, []selector{{"metadata.namespace", "=", namespace}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"items": rows})
}

func TestNodeRemoveSelectsInItsClusterOnly(t *testing.T) {
	f := console(t, map[string]any{"GET " + nodes: nodesOf, "GET /api/v1/clusters": twoClusters, "GET " + crds + "pods": `{"items":[]}`,
		"GET /api/v1/station/stations": func(w http.ResponseWriter, r *http.Request) {
			cluster := r.URL.Query().Get("cluster_id")
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"n1","namespace":"agent-`+cluster+`"},"spec":{"nodeUID":"uid-`+cluster+`"}}]}`)
		},
		"POST /api/v1/station/node-operations": `{"metadata":{"name":"op"}}`})
	if _, err := run("node", "remove", "--cluster-id", "b", "--select", "metadata.labels[x]=bad", "--yes", "--no-wait"); err == nil || !strings.Contains(err.Error(), "selects nothing") {
		t.Fatal(err)
	}
	if _, err := run("node", "remove", "--cluster-id", "absent", "--select", "metadata.name=n1", "--yes", "--no-wait"); err == nil || !strings.Contains(err.Error(), "no cluster absent") {
		t.Fatal(err)
	}
	want(t, f.sent(), []string{})
	// Without the cluster the row says which of the two it is.
	if _, err := run("node", "remove", "--select", "metadata.labels[x]=bad", "--yes", "--no-wait"); err != nil {
		t.Fatal(err)
	}
	if sent := f.sent(); len(sent) != 1 || !strings.Contains(sent[0], `"cluster_id":"a"`) || !strings.Contains(sent[0], `"node_uid":"uid-a"`) {
		t.Fatal(sent)
	}
}

func TestNodesOfOneNameAreToldApart(t *testing.T) {
	f := console(t, map[string]any{"GET " + nodes: nodesOf, "GET /api/v1/clusters": twoClusters,
		"PUT " + crds + "robots/power": `[{"namespace":"agent-a","name":"n1","status":200},{"namespace":"agent-b","name":"n1","status":200}]`, "PATCH " + nodes + "/n1": `{}`, "GET /api/v1/node-networks/n1": `{}`})
	if _, err := run("robot", "power", "off", "n1", "--yes"); err == nil || !strings.Contains(err.Error(), "2 Nodes are named n1") {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"robot", "power", "off", "n1", "--namespace", "agent-b", "--yes"},
		{"robot", "power", "off", "--select", "metadata.labels[x]=bad", "--yes"},
		{"node", "cordon", "--select", "metadata.labels[x]=bad", "-y"},
		{"node", "network", "n1", "--cluster-id", "b"},
	} {
		if _, err := run(args...); err != nil {
			t.Fatal(args, err)
		}
	}
	want(t, strings.Join(f.sent(), "\n"), strings.Join([]string{
		"PUT " + crds + `robots/power {"desired":"off","robots":[{"namespace":"agent-b","name":"n1"}]}`,
		"PUT " + crds + `robots/power {"desired":"off","robots":[{"namespace":"agent-a","name":"n1"}]}`,
		"PATCH " + nodes + `/n1?namespace=agent-a {"spec":{"unschedulable":true}}`,
	}, "\n"))
	for _, args := range [][]string{{"robot", "takeover"}, {"robot", "return"}, {"robot", "reboot"}} {
		if _, err := run(append(args, "n1", "--namespace", "elsewhere", "--yes")...); err == nil || !strings.Contains(err.Error(), "0 Nodes are named n1") {
			t.Fatal(args, err)
		}
	}
}

func TestTheNodesAreReadOnceForAllTargets(t *testing.T) {
	f := console(t, map[string]any{"GET " + nodes: `{"items":[{"metadata":{"name":"n1","namespace":"a"}},{"metadata":{"name":"n2","namespace":"a"}},{"metadata":{"name":"n3","namespace":"a"}}]}`,
		"GET /api/v1/clusters": `{"data":[]}`, "PATCH " + nodes + "/n1": `{}`, "PATCH " + nodes + "/n2": `{}`, "PATCH " + nodes + "/n3": `{}`})
	if _, err := run("node", "cordon", "n1", "n2", "n3", "-y"); err != nil {
		t.Fatal(err)
	}
	if len(f.asked) != 5 {
		t.Fatal(f.asked)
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

func TestRelayingIsAPublicHubs(t *testing.T) {
	f := console(t, map[string]any{
		"GET /api/v1/station/site-network/spec": `{"nodes":[{"clusterID":"a","nodeName":"n","endpoints":[{"scope":"Site"}]},{"clusterID":"a","nodeName":"twice"},{"clusterID":"a","nodeName":"twice"}]}`,
	})
	for node, refusal := range map[string]string{"n": "no public endpoint", "twice": "declares 2 nodes", "absent": "declares 0 nodes"} {
		if _, err := run("network", "relay", "a", node, "on", "-y"); err == nil || !strings.Contains(err.Error(), refusal) {
			t.Fatal(node, err)
		}
	}
	want(t, f.sent(), []string{})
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
	if _, err := run("storage", "upload", "s", file, "--prefix", "dir/", "-y"); err != nil {
		t.Fatal(err)
	}
	if _, err := run("storage", "download", "s", "dir/f.txt", filepath.Join(dir, "got")); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, "got"))
	want(t, string(data), "content")
	// The signed address is as good as the file: no error prints it.
	signed.Close()
	if _, err := run("storage", "download", "s", "dir/f.txt", filepath.Join(dir, "none")); err == nil || strings.Contains(err.Error(), signed.URL) {
		t.Fatal(err)
	}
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
	if _, err := run("pod", "upload", "p", filepath.Join(dir, "up"), "-y"); err != nil || !bytes.Equal(file, content) {
		t.Fatal(len(file), err)
	}
	if _, err := run("pod", "download", "p", "/x/up", filepath.Join(dir, "down")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "down")); !bytes.Equal(got, content) {
		t.Fatal(len(got))
	}
	if info, err := os.Stat(filepath.Join(dir, "down")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info.Mode(), err)
	}
	if _, err := run("pod", "download", "p", "/absent", filepath.Join(dir, "none")); err == nil || !strings.Contains(err.Error(), "no such file") {
		t.Fatal(err)
	}
}

// A download that breaks off, or is interrupted, leaves nothing that looks like the file; a file that was there stays.
func TestAnUnfinishedDownloadLeavesNoFile(t *testing.T) {
	interrupt := func() { _ = syscall.Kill(syscall.Getpid(), syscall.SIGINT) }
	signed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, "part")
		_ = http.NewResponseController(w).Flush()
		if r.URL.Path == "/interrupted" {
			interrupt()
			<-r.Context().Done()
		}
	}))
	defer signed.Close()
	console(t, map[string]any{
		"GET /api/v1/storage/storageclass/s/object/broken":      `{"url":"` + signed.URL + `/broken"}`,
		"GET /api/v1/storage/storageclass/s/object/interrupted": `{"url":"` + signed.URL + `/interrupted"}`,
		"GET " + crds + "pods/p/terminal": func(w http.ResponseWriter, r *http.Request) {
			connection, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer connection.Close()
			_, _, _ = connection.ReadMessage()
			_ = connection.WriteMessage(websocket.TextMessage, []byte(`{"type":"file-download-start","size":100}`))
			_ = connection.WriteMessage(websocket.BinaryMessage, []byte("part"))
			time.Sleep(100 * time.Millisecond) // until the command has made its file
			interrupt()
			_, _, _ = connection.ReadMessage()
		},
	})
	out := filepath.Join(t.TempDir(), "got")
	for _, args := range [][]string{{"storage", "download", "s", "broken", out}, {"storage", "download", "s", "interrupted", out}, {"pod", "download", "p", "/x", out}} {
		if _, err := run(args...); err == nil {
			t.Fatal(args)
		}
		if _, err := os.Stat(out); !os.IsNotExist(err) {
			t.Fatal(args, err)
		}
	}
	if err := os.WriteFile(out, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("storage", "download", "s", "broken", out); err == nil {
		t.Fatal("wrote over a file")
	}
	if data, _ := os.ReadFile(out); string(data) != "mine" {
		t.Fatal(string(data))
	}
}

// Ctrl-C ends kubectl, and the file with the reader's token goes.
func TestAnInterruptedKubectlLeavesNoToken(t *testing.T) {
	kubeconfig := ""
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost {
			_, _ = io.WriteString(w, `{"kind":"TokenRequest","apiVersion":"authentication.k8s.io/v1","status":{"token":"t"}}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Secret", "apiVersion": "v1", "data": map[string][]byte{"kubeconfig": []byte(kubeconfig)}})
	}))
	defer api.Close()
	kubeconfig = `{"clusters":[{"name":"c","cluster":{"server":"` + api.URL + `"}}],"contexts":[{"name":"c","context":{"cluster":"c"}}],"current-context":"c"}`
	images := map[string]string{}
	for _, component := range release.Components {
		images[component] = component + "@sha256:0"
	}
	released, _ := json.Marshal(map[string]any{"images": images})
	dir, temporary := t.TempDir(), t.TempDir()
	for name, content := range map[string]string{
		"kubeconfig": kubeconfig, "release.yaml": string(released),
		"environment.yaml": `{"release":"release.yaml","management":{"kubeconfig":"` + filepath.Join(dir, "kubeconfig") + `"}}`,
		"kubectl":          "#!/bin/sh\ntest -f \"$2\" && echo started\nkill -INT $PPID\nexec sleep 10\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("TMPDIR", temporary)
	out, err := run("release", "kubectl", "-e", filepath.Join(dir, "environment.yaml"), "--cluster", "c", "--", "get", "pods", "-w")
	if out != "started\n" || err == nil {
		t.Fatal(out, err)
	}
	if left, _ := os.ReadDir(temporary); len(left) != 0 {
		t.Fatal(left)
	}
}

// A mistake in a command's line shows its usage; a failure of its work does not, which would hide it.
func TestCommandsShowTheirUsageForTheirFlagsOnly(t *testing.T) {
	for _, test := range []struct {
		args  []string
		shows bool
	}{
		{[]string{"release", "state"}, true},
		{[]string{"release", "state", "-e", filepath.Join(t.TempDir(), "absent.yaml")}, false},
		{[]string{"job", "get"}, true},
		{[]string{"job", "get", "j", "--url", "nowhere"}, false},
	} {
		out, err := run(test.args...)
		if err == nil {
			t.Fatal(test.args)
		}
		want(t, strings.Contains(out, "Usage:"), test.shows)
	}
}
