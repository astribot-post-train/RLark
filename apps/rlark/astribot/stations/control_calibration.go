package stations

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	rlarkv1alpha1 "github.com/rlinf/rlark/api/rlark.io/v1alpha1"
	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

const (
	// CalibratedLabel is on a robot's Node while the calibration in force passed: the day it was made.
	CalibratedLabel = "rlark.io/calibrated"
	// CalibrationAnnotation is the calibration in force, a round's result with its id: what applications correct the
	// robot's cameras by. An agent keeps the robot-* ones of a management Node and removes others its node lacks.
	CalibrationAnnotation = "rlark.io/robot-calibration"
	// bodySerialAnnotation is the SN of a robot's body as the robot's tuner reads it.
	bodySerialAnnotation = "rlark.io/body-serial"

	calibrationRefused   = "a robot's calibration is set through PUT /api/v1/rlinf.io/v1alpha1/nodes/{name}/calibration and by the rounds that make it"
	maxCalibrationBody   = 16 << 20
	maxCalibrationResult = 32 << 10 // it goes on the Node, whose annotations hold 256 KiB in all
)

// calibratedCameras are the cameras a calibration measures: it passed when it has them all and rejected none.
var calibratedCameras = []string{"head", "left_wrist", "right_wrist"}

var pictureName = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

// CalibrationStore keeps the rounds of the robots' camera calibrations.
type CalibrationStore interface {
	AddCalibrationPose(context.Context, *db.RobotCalibration, *db.RobotCalibrationPose, map[string][]byte) error
	FinishCalibration(ctx context.Context, round *db.RobotCalibration, complete bool) (db.RobotCalibration, error)
	RobotCalibrations(ctx context.Context, bodySerial string) ([]db.RobotCalibration, error)
	RobotCalibration(ctx context.Context, bodySerial, id string) (db.RobotCalibration, []db.RobotCalibrationPose, error)
	CalibrationPicture(ctx context.Context, bodySerial, id string, pose int, name string) ([]byte, error)
}

func (r ControlRoutes) registerCalibrations(nodes gin.IRouter, requireOperator gin.HandlerFunc) {
	rounds := nodes.Group("/:name/calibrations", r.calibrationsKept)
	rounds.GET("", r.listCalibrations)
	rounds.GET("/:id", r.readCalibration)
	rounds.GET("/:id/poses/:number/pictures/:picture", r.readCalibrationPicture)
	rounds.PUT("/:id/poses/:number", r.addCalibrationPose)
	rounds.PUT("/:id/result", r.finishCalibration)
	nodes.PUT("/:name/calibration", requireOperator, r.calibrationsKept, r.setCalibration)
}

func (r ControlRoutes) calibrationsKept(c *gin.Context) {
	if r.Calibrations == nil {
		r.RespondError(c, refuse.New(http.StatusNotFound, refuse.NotConfigured, "calibrations need the Gateway's database"))
		c.Abort()
	}
}

// calibrationRound is what every write of a round says of it, so that whichever comes first starts it.
type calibrationRound struct {
	Holder    string    `json:"holder"`
	Episode   string    `json:"episode"`
	Code      string    `json:"code"`
	Method    string    `json:"method"`
	StartedAt time.Time `json:"started_at"`
}

// calibratedRobot is the robot's Node and the serial of its body, under which its calibrations are kept. On failure it has
// answered.
func (r ControlRoutes) calibratedRobot(c *gin.Context) (*rlarkv1alpha1.Node, string, bool) {
	namespace, name := c.Query("namespace"), c.Param("name")
	if !r.AuthorizeNode(c, namespace, name) {
		return nil, "", false
	}
	node, err := r.GetNode(c.Request.Context(), namespace, name)
	if err != nil {
		r.RespondError(c, err)
		return nil, "", false
	}
	serial := node.Annotations[bodySerialAnnotation]
	if serial == "" {
		r.RespondError(c, refuse.Conflict("the serial of the robot's body is not known: its calibrations are kept under it"))
		return nil, "", false
	}
	return node, serial, true
}

// roundBy is the request's round as its caller may write it: the Run that holds the robot, or an operator. On failure it
// has answered.
func (r ControlRoutes) roundBy(c *gin.Context, about calibrationRound) (*db.RobotCalibration, bool) {
	id, err := uuid.Parse(c.Param("id"))
	if err != nil || about.Method == "" || about.StartedAt.IsZero() {
		r.RespondError(c, refuse.Malformed("a round has a UUID, its method and when it started (started_at)"))
		return nil, false
	}
	node, serial, ok := r.calibratedRobot(c)
	if !ok {
		return nil, false
	}
	actor, claim := r.Actor(c), robotClaimOf(node)
	if holds := claim != nil && claim.Holder == about.Holder && claim.By == actor; !holds && !r.IsOperator(c) {
		r.RespondError(c, busy("the robot is not held by "+about.Holder+" for "+actor, map[string]any{"current": claim}))
		return nil, false
	}
	return &db.RobotCalibration{
		ID: id.String(), BodySerial: serial, Namespace: node.Namespace, Node: node.Name, Place: cmp.Or(node.Labels["rlark.io/place"], node.Labels[RobotPlaceLabel]),
		Holder: about.Holder, Episode: about.Episode, Code: about.Code, Method: about.Method, CreatedBy: actor,
		StartedAt: about.StartedAt,
	}, true
}

// addCalibrationPose answers PUT nodes/{name}/calibrations/{id}/poses/{number}: what the robot did and saw at one pose.
func (r ControlRoutes) addCalibrationPose(c *gin.Context) {
	var request struct {
		calibrationRound
		Record   json.RawMessage   `json:"record"`
		Pictures map[string][]byte `json:"pictures"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxCalibrationBody)
	number, err := strconv.Atoi(c.Param("number"))
	if bindErr := c.ShouldBindJSON(&request); bindErr != nil || err != nil || number < 1 || number > 999 || !isObject(request.Record) {
		r.RespondError(c, refuse.Malformed("a pose is numbered 1 to 999 and has a record; its pictures are base64 JPEGs"))
		return
	}
	for name, jpeg := range request.Pictures {
		if !pictureName.MatchString(name) || !bytes.HasPrefix(jpeg, []byte{0xff, 0xd8, 0xff}) {
			r.RespondError(c, refuse.Malformed("a picture is a JPEG with a name of a-z, 0-9 and _"))
			return
		}
	}
	round, ok := r.roundBy(c, request.calibrationRound)
	if !ok {
		return
	}
	pose := &db.RobotCalibrationPose{Number: number, Record: request.Record}
	if err := r.Calibrations.AddCalibrationPose(c.Request.Context(), round, pose, request.Pictures); err != nil {
		r.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": round.ID, "pose": number})
}

// finishCalibration answers PUT nodes/{name}/calibrations/{id}/result: the round's result kept and put in force. The first
// result stands: one sent again, its answer lost, only puts that in force.
func (r ControlRoutes) finishCalibration(c *gin.Context) {
	var request struct {
		calibrationRound
		Record json.RawMessage `json:"record"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxCalibrationResult)
	if err := c.ShouldBindJSON(&request); err != nil {
		r.RespondError(c, refuse.Malformed("a result is a round and its record, up to 32 KiB"))
		return
	}
	result, err := calibrationResultOf(request.Record)
	if err != nil {
		r.RespondError(c, refuse.Malformed(err.Error()))
		return
	}
	round, ok := r.roundBy(c, request.calibrationRound)
	if !ok {
		return
	}
	round.Record = request.Record
	kept, err := r.Calibrations.FinishCalibration(c.Request.Context(), round, result.complete())
	if err != nil {
		r.RespondError(c, err)
		return
	}
	r.putInForce(c, &kept)
}

// setCalibration answers PUT nodes/{name}/calibration: the finished round {id} in force, or none ("": a camera was
// changed or moved, and the robot counts as not calibrated).
func (r ControlRoutes) setCalibration(c *gin.Context) {
	var request struct {
		ID *string `json:"id"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.ID == nil {
		r.RespondError(c, refuse.Malformed("id must be a finished round of the robot, or an empty string"))
		return
	}
	if *request.ID == "" {
		if r.AuthorizeNode(c, c.Query("namespace"), c.Param("name")) {
			r.putInForce(c, nil)
		}
		return
	}
	round, _, ok := r.calibrationNamed(c, *request.ID)
	if !ok {
		return
	}
	if round.FinishedAt == nil {
		r.RespondError(c, refuse.Conflict("the round has no result"))
		return
	}
	r.putInForce(c, &round)
}

// putInForce writes the round's result on the robot's Node, with the label when it passed; nil takes both off.
func (r ControlRoutes) putInForce(c *gin.Context, round *db.RobotCalibration) {
	r.writeNode(c, "robot calibration", func(node *rlarkv1alpha1.Node) (nodeWrite, error) {
		if refused := notRobot(node); refused != nil {
			return nodeWrite{}, refused
		}
		var label, record any
		audit := []any{"id", ""}
		if round != nil {
			if node.Annotations[bodySerialAnnotation] != round.BodySerial {
				return nodeWrite{}, refuse.Conflict("the round is of another robot's body")
			}
			var result map[string]any
			if err := json.Unmarshal(round.Record, &result); err != nil {
				return nodeWrite{}, err
			}
			result["id"] = round.ID
			text, _ := json.Marshal(result)
			record, audit = string(text), []any{"id", round.ID, "passed", round.Passed}
			if round.Passed {
				label = result["date"]
			}
		}
		return nodeWrite{metadata: map[string]any{
			"labels":      map[string]any{CalibratedLabel: label},
			"annotations": map[string]any{CalibrationAnnotation: record},
		}, audit: audit}, nil
	})
}

// calibrationResult is what RLark reads of a round's result; the rest of it is for the applications.
type calibrationResult struct {
	Date    string `json:"date"`
	Cameras map[string]struct {
		Correction [][]float64 `json:"correction"`
	} `json:"cameras"`
	Rejected map[string]string `json:"rejected"`
}

func calibrationResultOf(record json.RawMessage) (calibrationResult, error) {
	var result calibrationResult
	err := json.Unmarshal(record, &result)
	shaped := err == nil && result.Cameras != nil
	for _, camera := range result.Cameras {
		shaped = shaped && len(camera.Correction) == 4
		for _, row := range camera.Correction {
			shaped = shaped && len(row) == 4
		}
	}
	if !shaped {
		return result, errors.New("a result has a date, cameras with their 4x4 correction, and the rejected ones with why")
	}
	if _, err := time.Parse(time.DateOnly, result.Date); err != nil {
		return result, errors.New("a result's date is a day, as 2026-12-28")
	}
	return result, nil
}

func (result calibrationResult) complete() bool {
	for _, camera := range calibratedCameras {
		if _, measured := result.Cameras[camera]; !measured {
			return false
		}
	}
	return len(result.Rejected) == 0
}

func isObject(record json.RawMessage) bool {
	return bytes.HasPrefix(bytes.TrimSpace(record), []byte("{"))
}

func (r ControlRoutes) listCalibrations(c *gin.Context) {
	_, serial, ok := r.calibratedRobot(c)
	if !ok {
		return
	}
	rounds, err := r.Calibrations.RobotCalibrations(c.Request.Context(), serial)
	if err != nil {
		r.RespondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"items": rounds})
}

// calibrationNamed is a round of the request's robot with its poses. On failure it has answered.
func (r ControlRoutes) calibrationNamed(c *gin.Context, id string) (db.RobotCalibration, []db.RobotCalibrationPose, bool) {
	var round db.RobotCalibration
	var poses []db.RobotCalibrationPose
	_, serial, ok := r.calibratedRobot(c)
	if !ok {
		return round, nil, false
	}
	err := sql.ErrNoRows
	if uuid.Validate(id) == nil {
		round, poses, err = r.Calibrations.RobotCalibration(c.Request.Context(), serial, id)
	}
	return round, poses, r.foundCalibration(c, err)
}

func (r ControlRoutes) readCalibration(c *gin.Context) {
	if round, poses, ok := r.calibrationNamed(c, c.Param("id")); ok {
		c.JSON(http.StatusOK, gin.H{"round": round, "poses": poses})
	}
}

func (r ControlRoutes) readCalibrationPicture(c *gin.Context) {
	_, serial, ok := r.calibratedRobot(c)
	if !ok {
		return
	}
	var jpeg []byte
	number, err := strconv.Atoi(c.Param("number"))
	if err != nil || uuid.Validate(c.Param("id")) != nil {
		err = sql.ErrNoRows
	} else {
		jpeg, err = r.Calibrations.CalibrationPicture(c.Request.Context(), serial, c.Param("id"), number, c.Param("picture"))
	}
	if !r.foundCalibration(c, err) {
		return
	}
	c.Header("Cache-Control", "private, max-age=86400, immutable") // a kept picture never changes
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "image/jpeg", jpeg)
}

// foundCalibration answers for a read that failed, with 404 for what is not there.
func (r ControlRoutes) foundCalibration(c *gin.Context, err error) bool {
	if errors.Is(err, sql.ErrNoRows) {
		err = refuse.New(http.StatusNotFound, "", "the robot has no such calibration")
	}
	if err != nil {
		r.RespondError(c, err)
	}
	return err == nil
}
