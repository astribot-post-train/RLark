package rlarkctl

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/spf13/cobra"

	"github.com/rlinf/rlark/apps/rlark/pkg/gateway"
)

// The requests composites make that no operation of the table does.
var compositeRequests = map[string]string{
	"POST /api/iam/login":                                 "login",
	"POST /api/iam/logout":                                "logout",
	"GET " + crds + "jobs/{}/logs":                        "job logs",
	"GET " + crds + "pods/{}/terminal":                    "pod terminal",
	"PUT " + nodes + "/{}/robot-power":                    "robot power",
	"PUT " + nodes + "/{}/robot-holder":                   "robot takeover",
	"PUT /api/v1/station/site-network/sites/{}/discovery": "network discovery",
	"PUT /api/v1/clusters/{}/addons/{}":                   "addon configure",
	"POST /api/v1/storage/storageclass/{}/upload":         "storage upload",
	"DELETE /api/v1/ssh-user-keys/{}":                     "sshkey delete",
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
	for request, use := range compositeRequests {
		exists(use)
		have[request] = true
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
	(&gateway.Gateway{}).RegisterRoutes(router)
	routes := map[string]bool{}
	parameter := regexp.MustCompile(`[:*][^/]+`)
	for _, route := range router.Routes() {
		if !strings.Contains(route.Path, "/tensorboard/") { // a proxy of whatever TensorBoard serves
			routes[route.Method+" "+parameter.ReplaceAllString(route.Path, "{}")] = true
		}
	}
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
	err := filepath.WalkDir("../../../rlark-ui/src", func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !regexp.MustCompile(`\.tsx?$`).MatchString(file) || strings.Contains(file, "mock") || strings.Contains(file, "generated") {
			return err
		}
		source, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		for _, call := range consoleCalls(string(source)) {
			count++
			if !have[call] {
				t.Errorf("%s: no command makes %s: add it to operations()", file, call)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if count < 140 {
		t.Fatalf("only %d calls were read from the console's source", count)
	}
}

var (
	pathConstant = regexp.MustCompile(`const (\w+) = "(/api/[^"]*)";`)
	pathHelper   = regexp.MustCompile("const (\\w+) = \\([^)]*\\)\\s*=>\\s*`([^`]*)`")
	helperCall   = `%s\((?:[^()]|\([^()]*\))*\)`
	resourceCall = regexp.MustCompile(`resourcePath\(\s*"(\w+)"(\s*,[^()]*)?\)`)
	joinedText   = regexp.MustCompile("`\\s*\\+\\s*\"([^\"]*)\"")
	apiText      = regexp.MustCompile("[`\"](/api/(?:v1|iam)/[^`\"\\s]*)[`\"]")
	methodOf     = regexp.MustCompile(`method: "([A-Z]+)"`)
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
		if !strings.HasPrefix(helper[2], "/api/") {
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
		method := "GET"
		if found := methodOf.FindStringSubmatch(after); found != nil {
			method = found[1]
		}
		path := source[place[2]:place[3]]
		actions := []string{""}
		if strings.Contains(path, "${action}") {
			actions = []string{"cordon", "uncordon", "drain", "undrain", "delist", "restore"}
		}
		for _, action := range actions {
			calls = append(calls, method+" "+holes.ReplaceAllString(strings.ReplaceAll(path, "${action}", action), "{}"))
		}
	}
	return calls
}

func TestConsoleCallsReadsNewCalls(t *testing.T) {
	calls := consoleCalls("const p = (s: string) => `/api/v1/x/${encodeURIComponent(s)}`;\nexport const api = {\n  list() {\n    return requestJson(p(site));\n  },\n  add(body: object) {\n    return request(`${p(site)}/more`, { method: \"POST\", body });\n  },\n};\n")
	if strings.Join(calls, " ") != "GET /api/v1/x/{} POST /api/v1/x/{}/more" {
		t.Fatal(calls)
	}
}
