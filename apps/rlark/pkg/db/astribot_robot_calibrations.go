package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/uptrace/bun"

	"github.com/rlinf/rlark/apps/rlark/astribot/refuse"
)

// RobotCalibration is one round of measuring a robot's cameras, kept under the serial of its body. Record is the result,
// null until the round is finished. InForce outlives the robot's Node, which goes when its vendor has the robot back.
type RobotCalibration struct {
	bun.BaseModel `bun:"table:robot_calibrations"`
	ID            string          `bun:",pk,type:uuid" json:"id"`
	BodySerial    string          `json:"body_serial"`
	Namespace     string          `json:"namespace"`
	Node          string          `json:"node"`
	Place         string          `json:"place"`
	Holder        string          `json:"holder"`
	Episode       string          `json:"episode"`
	Code          string          `json:"code"`
	Method        string          `json:"method"`
	CreatedBy     string          `json:"created_by"`
	StartedAt     time.Time       `json:"started_at"`
	FinishedAt    *time.Time      `json:"finished_at"`
	Passed        bool            `json:"passed"`
	InForce       bool            `json:"in_force"`
	Record        json.RawMessage `bun:",type:jsonb,nullzero" json:"record"`
}

// RobotCalibrationPose is what the robot did and saw at one pose of a round; Pictures are the names of its pictures.
type RobotCalibrationPose struct {
	bun.BaseModel `bun:"table:robot_calibration_poses"`
	CalibrationID string          `bun:",pk,type:uuid" json:"-"`
	Number        int             `bun:",pk" json:"number"`
	Record        json.RawMessage `bun:",type:jsonb" json:"record"`
	Pictures      []string        `bun:",array,scanonly" json:"pictures"`
}

type robotCalibrationPicture struct {
	bun.BaseModel `bun:"table:robot_calibration_pictures"`
	CalibrationID string `bun:",pk,type:uuid"`
	Pose          int    `bun:",pk"`
	Name          string `bun:",pk"`
	JPEG          []byte `bun:"jpeg"`
}

// errAnotherBody keeps a robot from writing into a round whose ID it knows but which is of another robot.
var errAnotherBody = refuse.Conflict("the round is of another robot's body")

// CalibrationsShown is how many rounds of a robot are listed, the newest first.
const CalibrationsShown = 50

// AddCalibrationPose keeps a pose and its JPEG pictures, and the round with its first. A pose sent again changes nothing,
// and a finished round takes no new one: its result was judged by those it had.
func (d *DB) AddCalibrationPose(ctx context.Context, round *RobotCalibration, pose *RobotCalibrationPose, pictures map[string][]byte) error {
	return d.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		if _, err := tx.NewInsert().Model(round).On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
			return err
		}
		var kept RobotCalibration
		err := tx.NewSelect().Model(&kept).Where("id = ? AND body_serial = ?", round.ID, round.BodySerial).For("UPDATE").Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return errAnotherBody
		}
		if err != nil {
			return err
		}
		pose.CalibrationID = round.ID
		inserted, err := tx.NewInsert().Model(pose).On("CONFLICT DO NOTHING").Exec(ctx)
		if err != nil {
			return err
		}
		if count, _ := inserted.RowsAffected(); count == 0 {
			return nil
		}
		if kept.FinishedAt != nil {
			return refuse.Conflict("the round is finished and takes no more poses")
		}
		for name, jpeg := range pictures {
			picture := &robotCalibrationPicture{CalibrationID: round.ID, Pose: pose.Number, Name: name, JPEG: jpeg}
			if _, err := tx.NewInsert().Model(picture).Exec(ctx); err != nil {
				return err
			}
		}
		return nil
	})
}

// FinishCalibration keeps a round's result, which stands once written, and answers the round as it is kept. It passed when
// its result did (complete) and its poses are there to show it.
func (d *DB) FinishCalibration(ctx context.Context, round *RobotCalibration, complete bool) (RobotCalibration, error) {
	kept := RobotCalibration{ID: round.ID}
	err := d.RunInTx(ctx, nil, func(ctx context.Context, tx bun.Tx) error {
		started := *round
		started.Record = nil
		if _, err := tx.NewInsert().Model(&started).On("CONFLICT DO NOTHING").Exec(ctx); err != nil {
			return err
		}
		if _, err := tx.NewUpdate().Model(round).WherePK().Where("finished_at IS NULL").
			Set("record = ?", round.Record).Set("finished_at = now()").
			Set("passed = ? AND EXISTS (SELECT 1 FROM robot_calibration_poses WHERE calibration_id = ?)", complete, round.ID).
			Exec(ctx); err != nil {
			return err
		}
		err := tx.NewSelect().Model(&kept).WherePK().Where("body_serial = ?", round.BodySerial).Scan(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return errAnotherBody // which takes the update back
		}
		return err
	})
	return kept, err
}

// PutCalibrationInForce has the round id alone in force on a robot's body, or none ("").
func (d *DB) PutCalibrationInForce(ctx context.Context, bodySerial, id string) error {
	_, err := d.NewUpdate().Model((*RobotCalibration)(nil)).Set("in_force = (id::text = ?)", id).Where("body_serial = ?", bodySerial).Exec(ctx)
	return err
}

// CalibrationInForce is the round in force on a robot's body; sql.ErrNoRows when none is.
func (d *DB) CalibrationInForce(ctx context.Context, bodySerial string) (RobotCalibration, error) {
	var round RobotCalibration
	err := d.NewSelect().Model(&round).Where("body_serial = ? AND in_force", bodySerial).Scan(ctx)
	return round, err
}

// RobotCalibrations are the newest rounds of a robot's body.
func (d *DB) RobotCalibrations(ctx context.Context, bodySerial string) ([]RobotCalibration, error) {
	rounds := []RobotCalibration{}
	err := d.NewSelect().Model(&rounds).Where("body_serial = ?", bodySerial).Order("started_at DESC").Limit(CalibrationsShown).Scan(ctx)
	return rounds, err
}

// RobotCalibration is one round of a robot's body with its poses; sql.ErrNoRows when that body has none of this ID.
func (d *DB) RobotCalibration(ctx context.Context, bodySerial, id string) (RobotCalibration, []RobotCalibrationPose, error) {
	round, poses := RobotCalibration{}, []RobotCalibrationPose{}
	if err := d.NewSelect().Model(&round).Where("id = ? AND body_serial = ?", id, bodySerial).Scan(ctx); err != nil {
		return round, nil, err
	}
	err := d.NewSelect().Model(&poses).Column("number", "record").
		ColumnExpr(`ARRAY(SELECT name FROM robot_calibration_pictures AS picture
			WHERE picture.calibration_id = robot_calibration_pose.calibration_id AND picture.pose = number ORDER BY name) AS pictures`).
		Where("calibration_id = ?", id).Order("number").Scan(ctx)
	return round, poses, err
}

// CalibrationPicture is one JPEG picture of a round of a robot's body; sql.ErrNoRows when there is none.
func (d *DB) CalibrationPicture(ctx context.Context, bodySerial, id string, pose int, name string) ([]byte, error) {
	var jpeg []byte
	err := d.NewSelect().TableExpr("robot_calibration_pictures AS picture").Column("jpeg").
		Join("JOIN robot_calibrations AS round ON round.id = picture.calibration_id").
		Where("round.body_serial = ? AND round.id = ? AND picture.pose = ? AND picture.name = ?", bodySerial, id, pose, name).
		Scan(ctx, &jpeg)
	return jpeg, err
}
