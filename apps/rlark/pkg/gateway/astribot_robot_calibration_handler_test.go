package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gin-gonic/gin"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/stations"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

// keptCalibrations is a store of rounds in memory, by ID.
type keptCalibrations struct {
	rounds map[string]*db.RobotCalibration
	poses  map[string][]db.RobotCalibrationPose
}

func (k keptCalibrations) start(round *db.RobotCalibration) *db.RobotCalibration {
	if k.rounds[round.ID] == nil {
		started := *round
		started.Record = nil
		k.rounds[round.ID] = &started
	}
	return k.rounds[round.ID]
}

func (k keptCalibrations) AddCalibrationPose(_ context.Context, round *db.RobotCalibration, pose *db.RobotCalibrationPose, _ map[string][]byte) error {
	k.start(round)
	k.poses[round.ID] = append(k.poses[round.ID], *pose)
	return nil
}

func (k keptCalibrations) FinishCalibration(_ context.Context, round *db.RobotCalibration, complete bool) (db.RobotCalibration, error) {
	kept, now := k.start(round), time.Now()
	if kept.FinishedAt == nil {
		kept.Record, kept.FinishedAt, kept.Passed = round.Record, &now, complete && len(k.poses[round.ID]) > 0
	}
	return *kept, nil
}

func (k keptCalibrations) PutCalibrationInForce(_ context.Context, serial, id string) error {
	for _, round := range k.rounds {
		if round.BodySerial == serial {
			round.InForce = round.ID == id
		}
	}
	return nil
}

func (k keptCalibrations) CalibrationInForce(_ context.Context, serial string) (db.RobotCalibration, error) {
	for _, round := range k.rounds {
		if round.BodySerial == serial && round.InForce {
			return *round, nil
		}
	}
	return db.RobotCalibration{}, sql.ErrNoRows
}

func (k keptCalibrations) RobotCalibrations(context.Context, string) ([]db.RobotCalibration, error) {
	return nil, nil
}

func (k keptCalibrations) RobotCalibration(_ context.Context, serial, id string) (db.RobotCalibration, []db.RobotCalibrationPose, error) {
	if round := k.rounds[id]; round != nil && round.BodySerial == serial {
		return *round, k.poses[id], nil
	}
	return db.RobotCalibration{}, nil, sql.ErrNoRows
}

func (k keptCalibrations) CalibrationPicture(context.Context, string, string, int, string) ([]byte, error) {
	return nil, sql.ErrNoRows
}

func TestARobotIsCalibratedByTheRunThatHoldsItAndLabelledWhenItPassed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	node := &rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "s1u-330", Namespace: "robots",
		Labels: map[string]string{"rlark.io/robot-id": "s1u_330", "rlark.io/place": "1-2", stations.RobotClaimLabel: "run-1"},
		Annotations: map[string]string{
			"rlark.io/body-serial":           "SN330",
			stations.RobotClaimSetAnnotation: `{"holder":"run-1","by":"service-account:fleet-runner"}`,
		},
	}}
	store := keptCalibrations{map[string]*db.RobotCalibration{}, map[string][]db.RobotCalibrationPose{}}
	routes := stations.ControlRoutes{
		Calibrations: store,
		NodeStore: stations.NodeStore{
			GetNode: func(context.Context, string, string) (*rlarkv1alpha1.Node, error) { return node, nil },
			PatchNode: func(_ context.Context, _, _ string, data []byte) (*rlarkv1alpha1.Node, error) {
				var patch struct {
					Metadata struct{ Labels, Annotations map[string]*string }
				}
				if err := json.Unmarshal(data, &patch); err != nil {
					return nil, err
				}
				for written, into := range map[*map[string]*string]map[string]string{
					&patch.Metadata.Labels: node.Labels, &patch.Metadata.Annotations: node.Annotations,
				} {
					for key, value := range *written {
						if value == nil {
							delete(into, key)
						} else {
							into[key] = *value
						}
					}
				}
				return node, nil
			},
		},
		AuthorizeNode: func(*gin.Context, string, string) bool { return true },
		Actor:         actorOf, IsOperator: isOperator, RespondError: respondErr,
	}
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(authSubjectKey, c.GetHeader("Actor"))
		c.Set(authRoleKey, c.GetHeader("Role"))
	})
	routes.Register(router.Group("/nodes"), requireOperator())

	const (
		runner, person = "service-account:fleet-runner", "alex"
		first, second  = "8f14e45f-ceea-467f-a9a4-0d5c1f0b6a01", "8f14e45f-ceea-467f-a9a4-0d5c1f0b6a02"
		imported       = "8f14e45f-ceea-467f-a9a4-0d5c1f0b6a03"
		about          = `"holder":"run-1","method":"tags","started_at":"2026-12-28T09:00:00Z"`
		one            = `{"correction":[[1,0,0,0],[0,1,0,0],[0,0,1,0],[0,0,0,1]]}`
		all            = `{"date":"2026-12-28","cameras":{"head":` + one + `,"left_wrist":` + one + `,"right_wrist":` + one + `},"rejected":{}}`
		without        = `{"date":"2026-12-29","cameras":{"head":` + one + `,"left_wrist":` + one + `,"right_wrist":` + one + `},"rejected":{"head":"4 mm off"}}`
		jpeg           = `"/9j/4AAQ"`
	)
	for _, step := range []struct {
		what, actor, role, path, body string
		status                        int
		label, inForce                string
	}{
		{"another account", person, "user", "calibrations/" + first + "/poses/1", `{` + about + `,"record":{}}`, 409, "", ""},
		{"no JPEG", runner, "user", "calibrations/" + first + "/poses/1", `{` + about + `,"record":{},"pictures":{"head":"aGk="}}`, 400, "", ""},
		{"a pose", runner, "user", "calibrations/" + first + "/poses/1", `{` + about + `,"record":{"joints":[1]},"pictures":{"head":` + jpeg + `}}`, 200, "", ""},
		{"no result yet", person, "operator", "calibration", `{"id":"` + first + `"}`, 409, "", ""},
		{"no matrix", runner, "user", "calibrations/" + first + "/result", `{` + about + `,"record":{"date":"2026-12-28","cameras":{"head":{"correction":1}}}}`, 400, "", ""},
		{"no correction", runner, "user", "calibrations/" + first + "/result", `{` + about + `,"record":{"date":"2026-12-28","cameras":{"head":{},"left_wrist":{},"right_wrist":{}}}}`, 400, "", ""},
		{"a 3x3 matrix", runner, "user", "calibrations/" + first + "/result", `{` + about + `,"record":{"date":"2026-12-28","cameras":{"head":{"correction":[[1,0,0],[0,1,0],[0,0,1]]}}}}`, 400, "", ""},
		{"rows of three", runner, "user", "calibrations/" + first + "/result", `{` + about + `,"record":{"date":"2026-12-28","cameras":{"head":{"correction":[[1,0,0],[0,1,0],[0,0,1],[0,0,0]]}}}}`, 400, "", ""},
		{"no cameras", runner, "user", "calibrations/" + first + "/result", `{` + about + `,"record":{"date":"2026-12-28"}}`, 400, "", ""},
		{"passed", runner, "user", "calibrations/" + first + "/result", `{` + about + `,"record":` + all + `}`, 200, "2026-12-28", first},
		{"a pose of another round", runner, "user", "calibrations/" + second + "/poses/1", `{` + about + `,"record":{}}`, 200, "2026-12-28", first},
		{"a camera rejected", runner, "user", "calibrations/" + second + "/result", `{` + about + `,"record":` + without + `}`, 200, "", second},
		{"not by a user", person, "user", "calibration", `{"id":""}`, 403, "", second},
		{"an earlier round again", person, "operator", "calibration", `{"id":"` + first + `"}`, 200, "2026-12-28", first},
		{"a camera changed", person, "operator", "calibration", `{"id":""}`, 200, "", ""},
		{"a result alone", person, "operator", "calibrations/" + imported + "/result", `{` + about + `,"record":` + all + `}`, 200, "", imported},
		{"an unknown round", person, "operator", "calibration", `{"id":"x"}`, 404, "", imported},
	} {
		request := httptest.NewRequest(http.MethodPut, "/nodes/s1u-330/"+step.path+"?namespace=robots", strings.NewReader(step.body))
		request.Header.Set("Actor", step.actor)
		request.Header.Set("Role", step.role)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		var inForce struct{ ID string }
		_ = json.Unmarshal([]byte(node.Annotations[stations.CalibrationAnnotation]), &inForce)
		if label := node.Labels[stations.CalibratedLabel]; response.Code != step.status || label != step.label || inForce.ID != step.inForce {
			t.Errorf("%s: %d %s, label %q, in force %q", step.what, response.Code, response.Body, label, inForce.ID)
		}
	}
	if place := store.rounds[first].Place; place != "1-2" {
		t.Errorf("the round was made at %q", place)
	}
	if refused := stations.ControlPatchConflict([]byte(`{"metadata":{"labels":{"rlark.io/calibrated":"2026-12-28"}}}`)); refused == "" {
		t.Error("a generic patch may set the label")
	}
}

func TestARobotsNewNodeGetsTheCalibrationInForceOnItsBody(t *testing.T) {
	finished := time.Now()
	round := func(serial, date string, passed, inForce bool) *db.RobotCalibration {
		return &db.RobotCalibration{ID: serial + date, BodySerial: serial, FinishedAt: &finished, Passed: passed, InForce: inForce,
			Record: json.RawMessage(`{"date":"` + date + `","cameras":{}}`)}
	}
	store := keptCalibrations{rounds: map[string]*db.RobotCalibration{
		"earlier": round("SN1", "2026-12-28", true, false), "in force": round("SN1", "2026-12-29", true, true),
		"rejected": round("SN2", "2026-12-29", false, true), "taken off": round("SN3", "2026-12-29", true, false),
		"replaced": round("SN4", "2026-12-28", true, true),
	}}
	node := func(name, serial, calibration string) rlarkv1alpha1.Node {
		return rlarkv1alpha1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "robots", Annotations: map[string]string{
			"rlark.io/body-serial": serial, stations.CalibrationAnnotation: calibration}}}
	}
	robots := []rlarkv1alpha1.Node{node("new", "SN1", ""), node("new-rejected", "SN2", ""), node("taken-off", "SN3", ""),
		node("calibrated", "SN4", `{"id":"newer"}`), node("body-unknown", "", "")}
	written := map[string]string{}
	routes := stations.ControlRoutes{Calibrations: store, NodeStore: stations.NodeStore{
		ListNodes: func(context.Context, string, metav1.ListOptions) (*rlarkv1alpha1.NodeList, error) {
			return &rlarkv1alpha1.NodeList{Items: robots}, nil
		},
		GetNode: func(_ context.Context, _, name string) (*rlarkv1alpha1.Node, error) {
			for i := range robots {
				if robots[i].Name == name {
					return &robots[i], nil
				}
			}
			return nil, sql.ErrNoRows
		},
		PatchNode: func(_ context.Context, _, name string, patch []byte) (*rlarkv1alpha1.Node, error) {
			written[name] += string(patch)
			return nil, nil
		},
	}}
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		routes.SweepCalibrations(ctx)
	})
	if len(written) != 2 || !strings.Contains(written["new"], `"rlark.io/calibrated":"2026-12-29"`) ||
		!strings.Contains(written["new"], `\"id\":\"SN12026-12-29\"`) ||
		!strings.Contains(written["new-rejected"], `"rlark.io/calibrated":null`) {
		t.Errorf("written: %v", written)
	}
}
