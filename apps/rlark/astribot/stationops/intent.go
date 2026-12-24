package stationops

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"
)

// desiredPowers are the power states a robot can be asked to have.
var desiredPowers = []string{"off", "powered", "ready"}

// intent is one request to the device, written as labels on its Node.
type intent struct {
	kind  string
	value string
}

// commandIntent is what a journalled command, issued at that time, writes on its robot's Node.
func commandIntent(command Command, issued time.Time) (intent, error) {
	timed := timedValue(command.Value, issued)
	switch command.Kind {
	case kindPower:
		if slices.Contains(desiredPowers, command.Value) {
			return intent{"power", timed}, nil
		}
	case kindPose:
		if command.Value == "stop" {
			return intent{"pose", timed}, nil
		}
	case kindRestart:
		if command.Value == "" {
			return intent{"restart", restartToken(command.NodeUID, command.ID)}, nil
		}
	}
	return intent{}, errors.New("unsupported station command")
}

// timedValue is a power or pose intent as it is written on the Node, and as the device repeats it once it is applied.
func timedValue(value string, issued time.Time) string {
	return value + "." + strconv.FormatInt(issued.UnixMilli(), 10)
}

func restartToken(uid, requestID string) string {
	digest := sha256.Sum256([]byte(uid + "\x00" + requestID))
	return "operator-" + hex.EncodeToString(digest[:10])
}

// restartReported says whether the device reported the end of the restart: booted again, or expired unclaimed.
func restartReported(labels map[string]string, token string) bool {
	return labels[restartCompletedLabel] == token || labels[restartExpiredLabel] == token
}

// intentRule is how one kind of intent takes the place of the one before it on the Node.
type intentRule struct {
	// capability is the label by which the device says it takes this kind of intent.
	capability string
	// writtenOnce is a kind whose intent, asked again, is not written again.
	writtenOnce bool
	follows     func(next string, before writtenIntent) bool
}

// writtenIntent is an intent the Node carries.
type writtenIntent struct {
	value string
	// ours is that it was written for this Node instance, not for an earlier one of the name.
	ours   bool
	labels map[string]string
}

func intentOn(labels map[string]string, uid, kind string) writtenIntent {
	label := stationLabelPrefix + kind
	return writtenIntent{value: labels[label], ours: labels[label+"-uid"] == uid, labels: labels}
}

var intentRules = map[string]intentRule{
	"power":   {capability: stationControlReady, follows: issuedAfter},
	"pose":    {capability: stationControlReady, follows: issuedAfter},
	"hold":    {capability: stationHoldReady, writtenOnce: true, follows: revisedAfter},
	"restart": {capability: stationRestartReady, writtenOnce: true, follows: restartOver},
}

// checkOrder says whether the intent is on the Node already, or refuses it as older than (or racing) the one written there.
func checkOrder(labels map[string]string, uid string, next intent) (unchanged bool, err error) {
	rule, before := intentRules[next.kind], intentOn(labels, uid, next.kind)
	switch {
	case before.value == "":
		return false, nil
	case before.value == next.value:
		return before.ours && rule.writtenOnce, nil
	case rule.follows(next.value, before):
		return false, nil
	}
	return false, ErrConflict
}

// restartOver lets a restart follow one that is over, or one of an earlier Node instance.
func restartOver(_ string, before writtenIntent) bool {
	return !before.ours || restartReported(before.labels, before.value)
}

func revisedAfter(next string, before writtenIntent) bool {
	return intentOrder(next) > intentOrder(before.value)
}

// issuedAfter orders the power or pose intents (value.time) of a Node: a stop wins over another of the same millisecond.
func issuedAfter(next string, before writtenIntent) bool {
	written, issued := intentOrder(before.value), intentOrder(next)
	if issued == written {
		return strings.HasPrefix(next, "stop.")
	}
	return issued > written
}

// intentOrder is the part of a value that orders it, its second: the time of a power or pose intent
// (value.time), the revision of a hold (id.revision.deadline). A value without one is older than any other.
func intentOrder(value string) int64 {
	_, rest, _ := strings.Cut(value, ".")
	order, _, _ := strings.Cut(rest, ".")
	number, err := strconv.ParseInt(order, 10, 64)
	if err != nil {
		return 0
	}
	return number
}
