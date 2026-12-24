package rlarkctl

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"

	"github.com/rlinf/rlark/apps/rlark/pkg/gateway"
)

// compositeRequests is what the commands that are not of the table send, each as it is run: the request's method and
// path, and the beginning of its body. They are the coverage of these requests and the test of them.
var compositeRequests = []struct{ use, args, request, body string }{
	{"login", "", "POST /api/iam/login", `{"password":"pw","username":"alex"}`},
	{"logout", "logout", "POST /api/iam/logout", ""},
	{"job wait", "job wait j --until Stopped", "GET " + crds + "jobs/{}", ""},
	{"job clean-start", "job clean-start j -y", "PATCH " + crds + "jobs/{}", `{"spec":{"suspended":true}}`},
	{"job clean-start", "job clean-start j -y", "POST " + crds + "jobs/{}/start", ""},
	{"job logs", "job logs j", "GET " + crds + "jobs/{}/logs", ""},
	{"pod terminal", "pod terminal p", "GET " + crds + "pods/{}/terminal", ""},
	{"pod upload", "pod upload p FILE -y", "GET " + crds + "pods/{}/terminal", ""},
	{"pod download", "pod download p /x OUT", "GET " + crds + "pods/{}/terminal", ""},
	{"node remove", "node remove s1u-1 --no-wait -y", "POST /api/v1/station/node-operations", `{"action":"Remove","cluster_id":"a","node_name":"s1u-1","node_uid":"uid-1","request_id":"remove-`},
	{"robot power", "robot power off s1u-1 -y", "PUT " + crds + "robots/power", `{"desired":"off","robots":[{"namespace":"agent-a","name":"s1u-1"}]}`},
	{"robot stop-move", "robot stop-move s1u-1", "POST " + crds + "robots/pose", `{"action":"stop","robots":[{"namespace":"agent-a","name":"s1u-1"}]}`},
	{"robot takeover", "robot takeover s1u-1 --no-wait -y", "PUT " + nodes + "/{}/robot-holder", `{"holder":"rlark"}`},
	{"robot return", "robot return s1u-1 --no-wait -y", "PUT " + nodes + "/{}/robot-holder", `{"holder":"vendor"}`},
	{"robot reboot", "robot reboot s1u-1 --timeout 5ms -y", "PATCH " + nodes + "/{}", `{"metadata":{"labels":{"rlark.io/restart-request":"ctl-`},
	{"network relay", "network relay a hub on -y", "PUT /api/v1/station/site-network/spec", `{"nodes":[{"clusterID":"a","endpoints":[{"scope":"Public"}],"nodeName":"hub","relay":true}],"resourceVersion":"9"}`},
	{"network discovery", `network discovery lab -d {"enabled":true} -y`, "PUT /api/v1/station/site-network/sites/{}/discovery", `{"discovery":{"enabled":true},"resourceVersion":"8"}`},
	{"network discovery", "network discovery lab --off -y", "PUT /api/v1/station/site-network/sites/{}/discovery", `{"discovery":null,"resourceVersion":"8"}`},
	{"addon configure", "addon configure a x --values l=n -y", "PUT /api/v1/clusters/{}/addons/{}", `{"addonName":"x","values":{"k":"v","l":"n"},"version":"1"}`},
	{"storage upload", "storage upload s FILE -y", "POST /api/v1/storage/storageclass/{}/upload", ""},
	{"storage download", "storage download s f OUT", "GET /api/v1/storage/storageclass/{}/object/{}", ""},
	{"sshkey delete", "sshkey delete alex FILE -y", "DELETE /api/v1/ssh-user-keys/{}", ""},
	{"user disable", "user disable bo -y", "PUT /api/iam/users/{}", `{"disabled":true,"displayName":"Bo","role":"viewer"}`},
	{"user enable", "user enable bo -y", "PUT /api/iam/users/{}", `{"disabled":false,"displayName":"Bo","role":"viewer"}`},
}

// pathPattern is a path with holes as a whole address without its query.
func pathPattern(request string) *regexp.Regexp {
	return regexp.MustCompile(`^` + strings.ReplaceAll(regexp.QuoteMeta(request), `\{\}`, `[^/? ]+`) + `(\?\S*)?( |$)`)
}

func TestCompositesSendWhatTheyCover(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, []byte("ssh-ed25519 AAAA"), 0o600); err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, composite := range compositeRequests {
		listed[composite.use] = true
		t.Run(composite.args, func(t *testing.T) {
			content := []byte("content")
			f := console(t, map[string]any{
				"POST /api/iam/login":                         `{"token":"token"}`,
				"POST /api/iam/logout":                        `{}`,
				"GET " + crds + "jobs/j":                      `{"status":{"phase":"Stopped"}}`,
				"PATCH " + crds + "jobs/j":                    `{}`,
				"POST " + crds + "jobs/j/start":               `{}`,
				"GET " + crds + "jobs/j/logs":                 `{}`,
				"GET " + crds + "pods/p/terminal":             terminalPod(t, &content),
				"GET " + crds + "pods":                        `{"items":[]}`,
				"GET " + nodes:                                oneNode,
				"GET /api/v1/clusters":                        oneCluster,
				"GET " + node1:                                `{"metadata":{"resourceVersion":"7","labels":{"rlark.io/power-state":"off"}},"status":{"kubernetesNodeUID":"uid-1"}}`,
				"PATCH " + node1:                              `{}`,
				"PUT " + crds + "robots/power":                `[]`,
				"POST " + crds + "robots/pose":                `[]`,
				"PUT " + node1 + "/robot-holder":              `{}`,
				"GET /api/v1/station/machines":                `{"items":[{"node_name":"s1u-1","cluster_id":"a"}]}`,
				"GET /api/v1/station/stations":                `{"items":[{"metadata":{"name":"s1u-1","namespace":"agent-a"},"spec":{"nodeUID":"uid-1"}}]}`,
				"GET /api/v1/station/stations/s1u-1":          `{"spec":{"nodeUID":"uid-1"}}`,
				"POST /api/v1/station/node-operations":        `{"metadata":{"name":"op"}}`,
				"GET " + siteNetwork:                          `{"resourceVersion":"8"}`,
				"GET " + siteNetwork + "/spec":                `{"resourceVersion":"9","nodes":[{"clusterID":"a","nodeName":"hub","endpoints":[{"scope":"Public"}]}]}`,
				"PUT " + siteNetwork + "/spec":                `{}`,
				"PUT " + siteNetwork + "/sites/lab/discovery": `{}`,
				"GET /api/v1/clusters/a/addons/x":             `{"data":{"spec":{"addonName":"x","version":"1","values":{"k":"v"}}}}`,
				"PUT /api/v1/clusters/a/addons/x":             `{}`,
				"POST /api/v1/storage/storageclass/s/upload":  `{}`,
				"GET /api/v1/storage/storageclass/s/object/f": `{"url":"http://127.0.0.1:1/f"}`,
				"GET /api/v1/ssh-user-keys":                   `[{"index":1,"user":"alex","public_key":"ssh-ed25519 AAAA"}]`,
				"DELETE /api/v1/ssh-user-keys/1":              `{}`,
				"GET /api/iam/users":                          `{"users":[{"id":"u1","username":"bo","displayName":"Bo","role":"viewer"}]}`,
				"PUT /api/iam/users/u1":                       `{}`,
			})
			if err := (config{URL: f.URL, Token: "token"}).save(); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "out")
			if composite.use == "login" { // its password is typed
				_, _ = signIn(t.Context(), f.URL, "alex", "pw")
			} else {
				args := strings.Fields(strings.NewReplacer("FILE", file, "OUT", out).Replace(composite.args))
				_, _ = runWith("exit 3\n", args...)
			}
			pattern := pathPattern(composite.request)
			sends := func(asked string) bool {
				end := pattern.FindStringIndex(asked)
				return end != nil && strings.HasPrefix(asked[end[1]:], composite.body)
			}
			if !slices.ContainsFunc(f.asked, sends) {
				t.Fatalf("%s %s was not sent:\n%s", composite.request, composite.body, strings.Join(f.asked, "\n"))
			}
			// What is done is asked about, but for one's own session and for a stop.
			command, yes := strings.CutSuffix(composite.args, " -y")
			if !yes && !strings.HasPrefix(composite.request, "GET ") && composite.use != "login" && composite.use != "logout" && composite.use != "robot stop-move" {
				t.Fatal("it does not ask")
			}
			if yes {
				f.asked = nil
				question(t, strings.Fields(strings.ReplaceAll(command, "FILE", file))...)
				if slices.ContainsFunc(f.asked, sends) {
					t.Fatal("it did not wait for the answer")
				}
			}
		})
	}
	// No command is outside the table and this list.
	inTable := map[string]bool{"station register": true}
	for _, op := range operations() {
		inTable[strings.Join(strings.Fields(op.use)[:2], " ")] = true
	}
	for _, group := range apiCommands() {
		for _, cmd := range group.Commands() {
			if use := group.Name() + " " + cmd.Name(); !inTable[use] && !listed[use] {
				t.Errorf("%s is not in compositeRequests", use)
			}
		}
	}
}

// sharedRequests are the operations whose method and path another operation or a composite has too: only what they send tells them
// apart, so each is run. A console call of the same method and path but another body is told apart by consolePatches.
var sharedRequests = []struct{ args, sent string }{
	{"job stop j -y", `PATCH ` + crds + `jobs/j {"spec":{"suspended":true}}`},
	{"job restart j -y", `PATCH ` + crds + `jobs/j {"metadata":{"annotations":{"rlark.io/restarted-at":"NOW"}},"spec":{"suspended":false}}`},
	{"job display-name j new -y", `PATCH ` + crds + `jobs/j {"metadata":{"annotations":{"rlark.io/display-name":"new"}}}`},
	{"job set-tags j team=a -y", `PATCH ` + crds + `jobs/j {"spec":{"tags":[{"key":"team","values":["a"]}]}}`},
	{`job patch j -d {"spec":{"k":1}} -y`, `PATCH ` + crds + `jobs/j {"spec":{"k":1}}`},
	{"workflow stop w -y", `PATCH ` + crds + `workflows/w {"spec":{"suspended":true}}`},
	{"workflow start w", `PATCH ` + crds + `workflows/w {"spec":{"suspended":false}}`},
	{`workflow patch w -d {"spec":{"k":1}} -y`, `PATCH ` + crds + `workflows/w {"spec":{"k":1}}`},
	{"node cordon s1u-1 -y", `PATCH ` + node1 + `?namespace=agent-a {"spec":{"unschedulable":true}}`},
	{"node label s1u-1 k=v -y", `PATCH ` + node1 + `/patch-labels?namespace=agent-a {"labels":{"k":"v"}}`},
	{"node taint s1u-1 k=v:NoSchedule -y", `PATCH ` + node1 + `/patch-labels?namespace=agent-a {"taints":[{"effect":"NoSchedule","key":"k","value":"v"}]}`},
	{"node taint s1u-1 - -y", `PATCH ` + node1 + `/patch-labels?namespace=agent-a {"taints":[]}`},
	{"node annotate s1u-1 k=v -y", `PATCH ` + node1 + `?namespace=agent-a {"metadata":{"annotations":{"k":"v"}}}`},
	{`node patch s1u-1 -d {"spec":{"k":1}} -y`, `PATCH ` + node1 + `?namespace=agent-a {"spec":{"k":1}}`},
	{"node list --namespace agent-a", `GET ` + nodes + `?namespace=agent-a`},
	{"robot list --namespace agent-a", `GET ` + nodes + `?namespace=agent-a`},
	{"robot ssh-keys", `GET /api/v1/robot-ssh`},
	{"robot ssh-config", `GET /api/v1/robot-ssh?format=ssh_config`},
	{"robot known-hosts", `GET /api/v1/robot-ssh?format=known_hosts`},
	{"robot roll-call-status s1u-1 agent-a uid-1", `POST ` + crds + `robots/pose {"action":"roll_call_status","robots":[{"namespace":"agent-a","name":"s1u-1","node_uid":"uid-1"}]}`},
	{"robot stop-roll-call s1u-1 agent-a uid-1 773576a1-5984-42d7-9db1-bad01837fd25", `POST ` + crds + `robots/pose {"action":"roll_call_stop","robots":[{"namespace":"agent-a","name":"s1u-1","node_uid":"uid-1"}],"request_id":"ID"}`},
	{"job get j", `GET ` + crds + `jobs/j`},
	{"job start j", `POST ` + crds + `jobs/j/start`},
	{"admission clear n --cluster-id a -y", `POST /api/v1/station/node-operations {"action":"Remove","cluster_id":"a","node_name":"n","request_id":"restart-ID"}`},
	{`network set-spec -d {"names":{}} -y`, `PUT /api/v1/station/site-network/spec {"names":{}}`},
	{"storage url s f --out -", `GET /api/v1/storage/storageclass/s/object/f?expire=3600`},
	{"user update u1 --display-name Bo --role viewer -y", `PUT /api/iam/users/u1 {"displayName":"Bo","role":"viewer"}`},
	{"provision create --type gpu --site s --address h --user u --password-file PASSWORD -y", `POST /api/v1/cluster-provisions {"address":"h","password":"pw","port":22,"site":"s","type":"gpu","user":"u"}`},
	{"provision create-by-code --type gpu --site s --node-name n", `POST /api/v1/cluster-provisions {"node_name":"n","site":"s","type":"gpu"}`},
}

func TestOperationsOfOneRequestAreToldApart(t *testing.T) {
	password := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(password, []byte("pw"), 0o600); err != nil {
		t.Fatal(err)
	}
	now, id := regexp.MustCompile(`\d{4}-\d\d-\d\dT[\d:]+Z`), regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	tested := map[string]bool{}
	for _, test := range sharedRequests {
		f := console(t, map[string]any{"GET " + nodes: oneNode, "GET /api/v1/clusters": oneCluster, "PATCH " + node1: `{}`, "PATCH " + node1 + "/patch-labels": `{}`,
			"PATCH " + crds + "jobs/j": `{}`, "PATCH " + crds + "workflows/w": `{}`, "POST /api/v1/cluster-provisions": `{}`,
			"GET " + crds + "jobs/j": `{}`, "POST " + crds + "jobs/j/start": `{}`, "POST /api/v1/station/node-operations": `{}`, "PUT " + siteNetwork + "/spec": `{}`,
			"GET /api/v1/storage/storageclass/s/object/f": `{}`, "PUT /api/iam/users/u1": `{}`, "POST " + crds + "robots/pose": `[]`, "GET /api/v1/robot-ssh": `{"items":[]}`})
		if _, err := run(strings.Fields(strings.ReplaceAll(test.args, "PASSWORD", password))...); err != nil {
			t.Error(test.args, err)
		} else if sent := id.ReplaceAllString(now.ReplaceAllString(f.asked[len(f.asked)-1], "NOW"), "ID"); sent != test.sent {
			t.Errorf("%s sent %s, not %s", test.args, sent, test.sent)
		}
		tested[strings.Join(strings.Fields(test.args)[:2], " ")] = true
	}
	of := map[string][]string{}
	for _, op := range operations() {
		request := op.method + " " + holes.ReplaceAllString(op.path, "{}")
		of[request] = append(of[request], strings.Join(strings.Fields(op.use)[:2], " "))
	}
	shared := map[string]bool{}
	for _, composite := range compositeRequests {
		shared[composite.request] = true
	}
	for request, uses := range of {
		for _, use := range uses {
			if (len(uses) > 1 || shared[request]) && !tested[use] {
				t.Errorf("%s: %s is not in sharedRequests", request, use)
			}
		}
	}
}

// consolePatches are the bodies the console patches objects with, as written in its source without their spaces, and
// the commands that send them: buttons of one method and path differ in nothing else.
var consolePatches = map[string]string{
	`body`:                                     "job patch",
	`jobName,patchBody`:                        "job patch",
	`{spec:{suspended:true}}`:                  "job stop",
	`{spec:{suspended:stopped}}`:               "workflow stop",
	`{spec:{unschedulable:true}}`:              "node cordon",
	`{spec:{unschedulable}}`:                   "node uncordon",
	`{labels:labelsPatch}`:                     "node label",
	`{metadata:{annotations:patch}}`:           "node annotate",
	`{metadata:{annotations:annotationPatch}}`: "node annotate",
	`{metadata:{annotations:{"rlark.io/restarted-at":newDate().toISOString(),},},spec:{suspended:false},}`: "job restart",
	`{metadata:{annotations:{"rlark.io/display-name":trimmed},},}`:                                         "job display-name",
	`{metadata:{labels:{[RESTART_REQUEST_LABEL]:requestID},resourceVersion,},}`:                            "robot reboot",
	`{spec:{tags:`: "job set-tags",
}

var patchCall = regexp.MustCompile(`(?:Api\.patch|PatchJob)\(|method: "PATCH",\s*body`)

// patchBodies are the bodies of a source's patches: the object a call has, or where it has none the whole of it.
func patchBodies(source string) []string {
	var bodies []string
	for _, place := range patchCall.FindAllStringIndex(source, -1) {
		rest := source[place[1]:]
		if strings.HasSuffix(source[:place[1]], "body") {
			if !strings.HasPrefix(rest, ": ") { // the shorthand, or a name that begins so
				bodies = append(bodies, "body")
				continue
			}
			rest = rest[2:]
		}
		depth, end := 0, 0
		for end < len(rest) && depth >= 0 {
			switch rest[end] {
			case '(', '{', '[':
				depth++
			case ')', '}', ']':
				depth--
			case ';':
				depth = -1
			}
			end++
		}
		text := strings.Join(strings.Fields(rest[:end-1]), "")
		if open := strings.IndexByte(text, '{'); open >= 0 {
			text = text[open:]
			depth = 0
			for i := range text {
				switch text[i] {
				case '{':
					depth++
				case '}':
					depth--
				}
				if depth == 0 {
					text = text[:i+1]
					break
				}
			}
		}
		bodies = append(bodies, text)
	}
	return bodies
}

// What has no command, and why.
var withoutCommand = map[string]string{
	"POST /api/v1/auth/login":                    "the Gateway's own sign-in, which the console's nginx answers 403",
	"GET /api/iam/session":                       "gives the browser its token back; user me says who it is",
	"POST /api/v1/vendor-pages/{}/offer":         "a browser's WebRTC; robot camera and camera-stream show the same",
	"POST " + nodes + "/{}/cameras/{}/whep":      "a browser's WebRTC; robot camera-stream shows the same",
	"PUT " + nodes + "/{}/cameras/{}/whep/{}":    "a browser's WebRTC",
	"DELETE " + nodes + "/{}/cameras/{}/whep/{}": "a browser's WebRTC",
}

var holes = regexp.MustCompile(`\{[^}]*\}(\.jpg)?|\$\{[^}]*\}(\.jpg)?`)

func covered(t *testing.T) map[string]bool {
	t.Helper()
	root := &cobra.Command{Use: "rlarkctl"}
	root.AddCommand(Commands()...)
	have := map[string]bool{}
	exists := func(use string) {
		words := strings.Fields(use)
		words = words[:min(len(words), 2)]
		if cmd, _, err := root.Find(words); err != nil || cmd.CommandPath() != "rlarkctl "+strings.Join(words, " ") {
			t.Errorf("there is no command %s", use)
		}
	}
	for _, op := range operations() {
		exists(op.use)
		have[op.method+" "+holes.ReplaceAllString(op.path, "{}")] = true
	}
	for _, composite := range compositeRequests {
		exists(composite.use)
		have[composite.request] = true
	}
	for request := range withoutCommand {
		have[request] = true
	}
	return have
}

// Every route of the Gateway and of IAM has a command, and every command a route.
func TestEveryRouteHasACommand(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	gateway.NewGateway(gateway.Config{AstribotConfig: gateway.AstribotConfig{NetworkObservability: true}}).RegisterRoutes(router)
	routes := map[string]bool{}
	parameter := regexp.MustCompile(`[:*][^/]+`)
	for _, route := range router.Routes() {
		if !strings.Contains(route.Path, "/tensorboard/") { // a proxy of whatever TensorBoard serves
			routes[route.Method+" "+parameter.ReplaceAllString(route.Path, "{}")] = true
		}
	}
	// The independent station gateway registers this scoped write alongside the native Gateway routes.
	routes["POST "+nodes+"/{}/machine-restart"] = true
	routes["GET /api/v1/station/stations/{}/operations/{}"] = true
	source, err := os.ReadFile("../iam/server.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, found := range regexp.MustCompile(`"([A-Z]+ /api/[^"]+)"`).FindAllSubmatch(source, -1) {
		routes[holes.ReplaceAllString(string(found[1]), "{}")] = true
	}
	have := covered(t)
	for route := range routes {
		if !have[route] {
			t.Errorf("no command makes %s: add it to operations()", route)
		}
	}
	for request := range have {
		if !routes[request] {
			t.Errorf("there is no route %s", request)
		}
	}
}

// Every request the console's source makes has a command. The paths are read out of its template literals: a call the
// reading cannot follow is one written differently from all the others, and then belongs into this reading.
func TestEveryConsoleCallHasACommand(t *testing.T) {
	have := covered(t)
	count := 0
	patched := map[string]bool{}
	err := filepath.WalkDir("../../../rlark-ui/src", func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !regexp.MustCompile(`\.tsx?$`).MatchString(file) || strings.Contains(file, "mock") || strings.Contains(file, "generated") {
			return err
		}
		source, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		for _, call := range consoleCalls(string(source)) {
			if call == "PUT /api/v1/clusters/{}/{}" {
				for _, field := range []string{"display-name", "cluster-type", "location"} {
					if !have["PUT /api/v1/clusters/{}/"+field] {
						t.Errorf("no command writes cluster field %s", field)
					}
				}
				continue
			}
			count++
			if !have[call] {
				t.Errorf("%s: no command makes %s: add it to operations()", file, call)
			}
		}
		for _, body := range patchBodies(string(source)) {
			known := ""
			for listed := range consolePatches {
				if body == listed || strings.HasSuffix(listed, ":") && strings.HasPrefix(body, listed) {
					known = listed
				}
			}
			if known == "" {
				t.Errorf("%s: no command is known to patch %s: add it to operations() and consolePatches", file, body)
			}
			patched[known] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	root := &cobra.Command{Use: "rlarkctl"}
	root.AddCommand(Commands()...)
	for body, use := range consolePatches {
		if cmd, _, err := root.Find(strings.Fields(use)); err != nil || cmd.CommandPath() != "rlarkctl "+use || !patched[body] {
			t.Errorf("consolePatches: %s (%s): the console or the command has it no longer", body, use)
		}
	}
	if count < 155 {
		t.Fatalf("only %d calls were read from the console's source", count)
	}
}

var (
	pathConstant = regexp.MustCompile(`const (\w+) = "(/api/[^"]*)";`)
	pathHelper   = regexp.MustCompile("const (\\w+) = \\([^)]*\\)\\s*=>\\s*`([^`]*)`")
	helperCall   = `%s\((?:[^()]|\([^()]*\))*\)`
	resourceCall = regexp.MustCompile(`resourcePath\(\s*"(\w+)"(\s*,[^()]*)?\)`)
	joinedText   = regexp.MustCompile("`\\s*\\+\\s*\"([^\"]*)\"")
	apiText      = regexp.MustCompile("[`\"](?:\\$\\{protocol\\}//\\$\\{location\\.host\\})?(/api/(?:v1|iam)/[^`\"\\s]*)[`\"]")
	methodOf     = regexp.MustCompile(`\bmethod\s*(?::([^,}]*)|[,}])`)
	methodName   = regexp.MustCompile(`"([A-Z]+)"`)
	memberEnd    = regexp.MustCompile(`\n {2,4}\},?\n|\n\}\n`)
	resourceAPI  = regexp.MustCompile(`resourceApi<\w+>\("(\w+)"\)`)
)

func consoleCalls(source string) []string {
	source = regexp.MustCompile(`(?m)^\s*//.*$`).ReplaceAllString(source, "")
	for _, constant := range pathConstant.FindAllStringSubmatch(source, -1) {
		source = strings.Replace(source, constant[0], "", 1)
		source = strings.ReplaceAll(source, "${"+constant[1]+"}", constant[2])
		source = regexp.MustCompile(`\b`+constant[1]+`\b`).ReplaceAllLiteralString(source, "`"+constant[2]+"`")
	}
	for _, helper := range pathHelper.FindAllStringSubmatch(source, -1) {
		// resourcePath has a template in its template; resourceCall reads its calls below.
		if helper[1] == "resourcePath" || !strings.HasPrefix(helper[2], "/api/") {
			continue
		}
		source = strings.Replace(source, helper[0], "", 1)
		call := strings.Replace(helperCall, "%s", helper[1], 1)
		source = regexp.MustCompile(`\$\{`+call+`\}`).ReplaceAllLiteralString(source, helper[2])
		source = regexp.MustCompile(`\b`+call).ReplaceAllLiteralString(source, "`"+helper[2]+"`")
	}
	resource := func(call string) string {
		found := resourceCall.FindStringSubmatch(call)
		if found[2] == "" {
			return crds + found[1]
		}
		return crds + found[1] + "/{}"
	}
	source = regexp.MustCompile(`\$\{`+resourceCall.String()+`\}`).ReplaceAllStringFunc(source, resource)
	source = resourceCall.ReplaceAllStringFunc(source, func(call string) string { return "`" + resource(call) + "`" })
	source = joinedText.ReplaceAllString(source, "$1`")
	var calls []string
	for _, found := range resourceAPI.FindAllStringSubmatch(source, -1) {
		path := crds + found[1]
		calls = append(calls, "GET "+path, "GET "+path+"/{}", "PATCH "+path+"/{}")
		if found[1] != "pods" { // the Gateway has no such routes of Pods
			calls = append(calls, "POST "+path, "PUT "+path+"/{}", "DELETE "+path+"/{}")
		}
	}
	places := apiText.FindAllStringSubmatchIndex(source, -1)
	for i, place := range places {
		after := source[place[1]:]
		if i+1 < len(places) {
			after = source[place[1]:places[i+1][0]]
		}
		if end := memberEnd.FindStringIndex(after); end != nil {
			after = after[:end[0]]
		}
		methods := []string{"GET"}
		if found := methodOf.FindStringSubmatch(after); found != nil {
			methods = nil
			for _, name := range methodName.FindAllStringSubmatch(found[1], -1) {
				methods = append(methods, name[1])
			}
			if len(methods) == 0 { // no command makes it: the method has to be written where it is read
				methods = []string{"METHOD(" + strings.TrimSpace(found[1]) + ")"}
			}
		}
		path, _, _ := strings.Cut(source[place[2]:place[3]], "?")
		actions := []string{""}
		if strings.Contains(path, "${action}") {
			actions = []string{"cordon", "uncordon", "drain", "undrain", "delist", "restore"}
		}
		for _, action := range actions {
			for _, method := range methods {
				calls = append(calls, method+" "+holes.ReplaceAllString(strings.ReplaceAll(path, "${action}", action), "{}"))
			}
		}
	}
	return calls
}

func TestConsoleCallsReadsNewCalls(t *testing.T) {
	const resourcePath = "const crdRoot = \"/api/v1/crds\";\nconst resourcePath = (resource: string, name?: string) =>\n  `${crdRoot}/${resource}${name ? `/${encodeURIComponent(name)}` : \"\"}`;\n"
	call := func(text string) string {
		return "export const api = {\n  add(on: boolean) {\n    return " + text + ";\n  },\n};\n"
	}
	for source, want := range map[string]string{
		"const p = (s: string) => `/api/v1/x/${encodeURIComponent(s)}`;\nexport const api = {\n  list() {\n    return requestJson(p(site));\n  },\n  add(body: object) {\n    return request(`${p(site)}/more`, { method: \"POST\", body });\n  },\n};\n": "GET /api/v1/x/{} POST /api/v1/x/{}/more",
		resourcePath + call("request(`${resourcePath(\"jobs\", name)}/zap`, { method: \"POST\" })"):                                           "POST " + crds + "jobs/{}/zap",
		resourcePath + call("request(withQuery(resourcePath(\"nodes\", name) + \"/zap\", { namespace }), {\n      method: \"POST\",\n    })"): "POST " + crds + "nodes/{}/zap",
		call("request(`/api/v1/x/${name}`, { method: on ? \"PATCH\" : \"DELETE\" })"):                                                         "PATCH /api/v1/x/{} DELETE /api/v1/x/{}",
		call("request(`/api/v1/x/${name}`, { method })"):                                                                                      "METHOD() /api/v1/x/{}",
		call("request(`/api/v1/x/${name}`, { method: how })"):                                                                                 "METHOD(how) /api/v1/x/{}",
	} {
		if calls := strings.Join(consoleCalls(source), " "); calls != want {
			t.Errorf("%s\n%s", source, calls)
		}
	}
	bodies := patchBodies("await jobsApi.patch(job.name, {\n  spec: { zap: true },\n});\nrequest(x, { method: \"PATCH\", body: { labels: patch } });\nrequest(x, { method: \"PATCH\", body });")
	if strings.Join(bodies, " ") != "{spec:{zap:true},} {labels:patch} body" {
		t.Error(bodies)
	}
}
