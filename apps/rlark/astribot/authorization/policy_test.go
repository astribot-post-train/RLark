package authorization

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

// A misspelt scope or effect would never match, and a deny that never matches leaves the call allowed.
func TestPolicyRowsAreWellFormedAndUnique(t *testing.T) {
	for i, r := range policy {
		valid := (r.scope == "api" || r.scope == "page") && r.roles != "" && r.methods != "" &&
			strings.HasPrefix(r.path, "/") && (r.effect == "allow" || r.effect == "deny")
		if !valid {
			t.Errorf("invalid row %+v", r)
		}
		if slices.Contains(policy[:i], r) {
			t.Errorf("duplicate row %+v", r)
		}
	}
}

func TestAPIAllowlist(t *testing.T) {
	const resources = "/api/v1/rlinf.io/v1alpha1"
	tests := []struct {
		role, method, path string
		want               bool
	}{
		{"operator", http.MethodPost, resources + "/tasks", true},
		{"operator", http.MethodGet, resources + "/jobs/tags", true},
		{"operator", http.MethodPatch, resources + "/jobs/tags", false},
		{"operator", http.MethodPatch, resources + "/jobs/job-1", true},
		{"operator", http.MethodGet, resources + "/tasks/t1/tensorboard/assets/index.js", true},
		{"operator", http.MethodGet, resources + "/tasks/t1/tensorboard", false},
		{"viewer", http.MethodHead, resources + "/jobs/job-1/logs", true},
		{"viewer", http.MethodPost, resources + "/jobs", false},
		{"operator", http.MethodPut, resources + "/nodes/node1/robot-call-mute", true},
		{"operator", http.MethodPut, resources + "/nodes/node1/robot-pose", true},
		{"viewer", http.MethodPut, resources + "/nodes/node1/robot-call-mute", false},
		{"viewer", http.MethodPut, resources + "/nodes/node1/robot-pose", false},
		{"viewer", http.MethodGet, resources + "/nodes/node1/calibrations/r1/poses/1/pictures/head", true},
		{"operator", http.MethodPut, resources + "/nodes/node1/calibrations/r1/result", true},
		{"viewer", http.MethodPut, resources + "/nodes/node1/calibrations/r1/poses/1", false},
		{"viewer", http.MethodPut, resources + "/nodes/node1/calibration", false},
		{"robot-operator", http.MethodGet, resources + "/nodes/node1/calibrations", false},
		{"viewer", http.MethodGet, "/api/v1/storage/storageclass/site/object/folder/image.jpg", true},
		{"operator", http.MethodDelete, "/api/v1/storage/storageclass/site/object/logs/tensorboard/events.out", true},
		{"operator", http.MethodPost, resources + "/tasks/t1/tensorboard/assets/index.js", false},
		{"viewer", http.MethodDelete, "/api/v1/storage/storageclass/site/object/image.jpg", false},
		{"unknown", http.MethodGet, resources + "/jobs", false},
	}
	for _, tc := range tests {
		t.Run(tc.role+" "+tc.method+" "+tc.path, func(t *testing.T) {
			if got := AllowsAPI(tc.role, tc.method, tc.path); got != tc.want {
				t.Fatalf("AllowsAPI = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestPageRoles(t *testing.T) {
	for _, tc := range []struct {
		role, path string
		want       bool
	}{
		{"admin", "/admin/iam", true},
		{"operator", "/jobs", true},
		{"operator", "/admin/iam", false},
		{"operator", "/administrator", true},
		{"unknown", "/", false},
	} {
		t.Run(tc.role+" "+tc.path, func(t *testing.T) {
			if got := AllowsPage(tc.role, http.MethodGet, tc.path); got != tc.want {
				t.Fatalf("page access = %v, want %v", got, tc.want)
			}
		})
	}
}
