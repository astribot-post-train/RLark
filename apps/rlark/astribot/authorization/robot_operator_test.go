package authorization

import (
	"net/http"
	"testing"
)

func TestRobotOperatorPages(t *testing.T) {
	for _, page := range []string{
		"/admin/stations",
		"/assets/index-AbCd1234.js",
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			if !AllowsPage(RobotOperatorRole, method, page) {
				t.Errorf("denied %s %s", method, page)
			}
		}
		if AllowsPage(RobotOperatorRole, http.MethodPost, page) {
			t.Errorf("allowed POST %s", page)
		}
	}
	for _, page := range []string{
		"/", "/overview", "/jobs", "/terminal", "/admin", "/admin/iam",
		"/admin/stations/join", "/admin/stations/network", "/admin/stations/",
		"/ADMIN/STATIONS", "//admin/stations", "/admin/iam/../stations",
		"/assets", "/assets/extra/page", "/assets/../admin/stations",
	} {
		if AllowsPage(RobotOperatorRole, http.MethodGet, page) {
			t.Errorf("allowed GET %s", page)
		}
	}
}

func TestRobotOperatorAPI(t *testing.T) {
	const resources = "/api/v1/rlinf.io/v1alpha1"
	read := []string{
		"/api/v1/clusters",
		"/api/v1/station/stations?cluster_id=east",
		"/api/v1/station/stations/r1/body-state?cluster_id=east&node_uid=instance",
		"/api/v1/station/summary",
		resources + "/nodes/r1/cameras",
		resources + "/nodes/r1/cameras/front",
		resources + "/nodes/r1/cameras/front/stream",
	}
	for _, address := range read {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPost, http.MethodPatch, http.MethodDelete} {
			want := method == http.MethodGet || method == http.MethodHead
			if got := AllowsAPI(RobotOperatorRole, method, address); got != want {
				t.Errorf("AllowsAPI(%s, %s) = %v, want %v", method, address, got, want)
			}
		}
	}

	for _, control := range []struct{ method, address string }{
		{http.MethodPut, resources + "/robots/power"},
		{http.MethodPost, resources + "/robots/pose"},
		{http.MethodPost, resources + "/nodes/r1/machine-restart?namespace=east"},
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPut, http.MethodPost, http.MethodPatch, http.MethodDelete} {
			want := method == control.method
			if got := AllowsAPI(RobotOperatorRole, method, control.address); got != want {
				t.Errorf("AllowsAPI(%s, %s) = %v, want %v", method, control.address, got, want)
			}
		}
	}

	for _, denied := range []struct{ method, address string }{
		{http.MethodGet, "/api/v1/users"},
		{http.MethodGet, "/api/iam/users"},
		{http.MethodGet, "/api/v1/clusters/east"},
		{http.MethodGet, "/api/v1/site-nodes"},
		{http.MethodGet, "/api/v1/station/stations/r1"},
		{http.MethodGet, "/api/v1/station/node-events"},
		{http.MethodGet, "/api/v1/station/node-operations"},
		{http.MethodPost, "/api/v1/station/node-operations"},
		{http.MethodPost, "/api/v1/station/node-admissions"},
		{http.MethodDelete, "/api/v1/station/stations/r1"},
		{http.MethodGet, resources + "/jobs"},
		{http.MethodGet, resources + "/nodes"},
		{http.MethodGet, resources + "/nodes/r1"},
		{http.MethodPatch, resources + "/nodes/r1"},
		{http.MethodPost, resources + "/nodes/r1/robot-restart"},
		{http.MethodPut, resources + "/nodes/r1/robot-holder"},
		{http.MethodPut, resources + "/nodes/r1/robot-call-mute"},
		{http.MethodGet, resources + "/nodes/r1/station-logs"},
		{http.MethodGet, resources + "/nodes/r1/cameras/front/config"},
		{http.MethodPost, resources + "/nodes//machine-restart"},
		{http.MethodPost, resources + "/nodes/r1%2Fr2/machine-restart"},
		{http.MethodPost, resources + "/nodes/r1%252Fr2/machine-restart"},
		{http.MethodPost, resources + "/nodes/../nodes/r1/machine-restart"},
	} {
		if AllowsAPI(RobotOperatorRole, denied.method, denied.address) {
			t.Errorf("allowed %s %s", denied.method, denied.address)
		}
	}
}
