package db

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestRobotCalibrationsPostgres(t *testing.T) {
	dsn := os.Getenv("RLARK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set RLARK_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	cfg := DefaultConfig()
	cfg.Host, cfg.User, cfg.Database = parsed.Hostname(), parsed.User.Username(), strings.TrimPrefix(parsed.Path, "/")
	cfg.Port, err = strconv.Atoi(parsed.Port())
	require.NoError(t, err)
	cfg.Password, _ = parsed.User.Password()
	database, err := Open(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, database.Close()) })
	ctx := t.Context()
	require.NoError(t, database.Migrate(ctx))

	serial, started := "SN-"+uuid.NewString(), time.Now().UTC().Truncate(time.Microsecond)
	round := func(at time.Time) *RobotCalibration {
		return &RobotCalibration{ID: uuid.NewString(), BodySerial: serial, Node: "s1u-330", Place: "1-2", Method: "tags", StartedAt: at}
	}
	shown := round(started)
	pictures := map[string][]byte{"head": []byte("head"), "attempt2_head": []byte("again")}
	for range 2 { // sent again, its answer lost
		require.NoError(t, database.AddCalibrationPose(ctx, shown, &RobotCalibrationPose{Number: 1, Record: json.RawMessage(`{"a": 1}`)}, pictures))
	}
	require.NoError(t, database.AddCalibrationPose(ctx, shown, &RobotCalibrationPose{Number: 2, Record: json.RawMessage(`{}`)}, nil))

	kept, poses, err := database.RobotCalibration(ctx, serial, shown.ID)
	require.NoError(t, err)
	require.Nil(t, kept.FinishedAt)
	require.Empty(t, kept.Record)
	require.Len(t, poses, 2)
	require.Equal(t, []string{"attempt2_head", "head"}, poses[0].Pictures)
	require.JSONEq(t, `{"a": 1}`, string(poses[0].Record))
	require.Empty(t, poses[1].Pictures)

	other := *shown // another robot that writes under the ID of this round
	other.BodySerial, other.Record = "SN-"+uuid.NewString(), json.RawMessage(`{"date": "2026-12-01"}`)
	require.ErrorIs(t, database.AddCalibrationPose(ctx, &other, &RobotCalibrationPose{Number: 3, Record: json.RawMessage(`{}`)}, nil), errAnotherBody)
	_, err = database.FinishCalibration(ctx, &other, true)
	require.ErrorIs(t, err, errAnotherBody)

	shown.Record = json.RawMessage(`{"date": "2026-12-28"}`)
	finished, err := database.FinishCalibration(ctx, shown, true)
	require.NoError(t, err)
	require.True(t, finished.Passed)
	require.NotNil(t, finished.FinishedAt)
	shown.Record = json.RawMessage(`{"date": "2027-01-01"}`)
	again, err := database.FinishCalibration(ctx, shown, false)
	require.NoError(t, err)
	require.True(t, again.Passed)
	require.JSONEq(t, `{"date": "2026-12-28"}`, string(again.Record), "the first result stands")

	// The first pose sent again with something else, and a pose that comes after the result.
	require.NoError(t, database.AddCalibrationPose(ctx, shown, &RobotCalibrationPose{Number: 1, Record: json.RawMessage(`{"b": 2}`)},
		map[string][]byte{"late": []byte("late")}))
	require.ErrorContains(t, database.AddCalibrationPose(ctx, shown, &RobotCalibrationPose{Number: 3, Record: json.RawMessage(`{}`)}, nil), "finished")
	_, unchanged, err := database.RobotCalibration(ctx, serial, shown.ID)
	require.NoError(t, err)
	require.Equal(t, poses, unchanged)

	bare := round(started.Add(-time.Hour))
	bare.Record = json.RawMessage(`{"date": "2026-12-23"}`)
	imported, err := database.FinishCalibration(ctx, bare, true)
	require.NoError(t, err)
	require.False(t, imported.Passed, "a result without the poses that show it does not pass")

	for _, inForce := range []string{shown.ID, imported.ID} {
		require.NoError(t, database.PutCalibrationInForce(ctx, serial, inForce))
		round, err := database.CalibrationInForce(ctx, serial)
		require.NoError(t, err)
		require.Equal(t, inForce, round.ID)
	}
	require.NoError(t, database.PutCalibrationInForce(ctx, "another body", ""))
	_, err = database.CalibrationInForce(ctx, serial)
	require.NoError(t, err)
	require.NoError(t, database.PutCalibrationInForce(ctx, serial, ""))
	_, err = database.CalibrationInForce(ctx, serial)
	require.ErrorIs(t, err, sql.ErrNoRows)

	rounds, err := database.RobotCalibrations(ctx, serial)
	require.NoError(t, err)
	require.Len(t, rounds, 2)
	require.Equal(t, shown.ID, rounds[0].ID)

	jpeg, err := database.CalibrationPicture(ctx, serial, shown.ID, 1, "head")
	require.NoError(t, err)
	require.Equal(t, []byte("head"), jpeg)
	_, err = database.CalibrationPicture(ctx, "another body", shown.ID, 1, "head")
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, _, err = database.RobotCalibration(ctx, "another body", shown.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}
