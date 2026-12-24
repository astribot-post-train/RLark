package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestMain lets the scripts under test call this program itself: with AS_STATION_BOOTSTRAP it is station-bootstrap.
func TestMain(m *testing.M) {
	if os.Getenv("AS_STATION_BOOTSTRAP") != "" {
		main()
		return
	}
	os.Exit(m.Run())
}

// A machine that waits for its admission bears a Station API that cannot answer for a moment.
func TestRedeemBearsAPassingFailure(t *testing.T) {
	answers := []func(http.ResponseWriter){
		func(w http.ResponseWriter) {
			http.Error(w, `{"error":"bootstrap storage unavailable"}`, http.StatusServiceUnavailable)
		},
		func(w http.ResponseWriter) { _, _ = w.Write([]byte(`{"state":"ready","node_name":"n1"}`)) },
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		answer := answers[0]
		answers = answers[1:]
		answer(w)
	}))
	defer server.Close()
	if granted := redeem(server.Client(), server.URL, "code", "key"); granted.NodeName != "n1" {
		t.Fatalf("admitted as %q", granted.NodeName)
	}
}

// A helper command given another number of arguments than it takes ends with its usage: it does not go on to join the
// machine or to upgrade it, which this program does without one.
func TestAHelperWithTheWrongArgumentsDoesNothingElse(t *testing.T) {
	for arguments, usage := range map[string]string{
		"document-name document":      "usage: station-bootstrap document-name DOCUMENT NAME\n",
		"document-address one two":    "usage: station-bootstrap document-address DOCUMENT\n",
		"cert-sans config pki":        "usage: station-bootstrap cert-sans CONFIG_FILE PKI NEW_CONFIG_FILE [ADDRESS...]\n",
		"cert-addresses /nonexistent": "",
	} {
		command := exec.Command(os.Args[0], strings.Fields(arguments)...)
		command.Env = append(os.Environ(), "AS_STATION_BOOTSTRAP=1", "PHASE=images")
		output, err := command.CombinedOutput()
		if (err != nil) != (usage != "") || !strings.HasSuffix(string(output), usage) {
			t.Errorf("%s: %v %q, want %q", arguments, err, output, usage)
		}
	}
}

// The CA is a file, the one named or /ca.crt; the Job that moves a node hands it over in the environment.
func TestTheCAIsTakenFromWhereTheModeHasIt(t *testing.T) {
	file := t.TempDir() + "/ca.crt"
	if err := os.WriteFile(file, []byte("of the file"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RLARK_CA_FILE", file)
	t.Setenv("RLARK_CA", "of the Job")
	for migrate, want := range map[string]string{"": "of the file", "node": "of the Job"} {
		t.Setenv("RLARK_MIGRATE", migrate)
		if ca, err := givenCA(); err != nil || string(ca) != want {
			t.Errorf("RLARK_MIGRATE=%q: %q %v, want %q", migrate, ca, err, want)
		}
	}
}
