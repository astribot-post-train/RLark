// Package await waits for the peers a new node dials to take its key.
package await

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	"github.com/rlinf/rlark/astribot/station-gateway/config"
	"github.com/rlinf/rlark/astribot/station-gateway/stationapi"
	"github.com/rlinf/rlark/astribot/station-gateway/wireguard"
	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// propagation is Station API's answer to a node that waits for its peers (/v1/network/propagation).
type propagation = nodeapi.PropagationAnswer[json.RawMessage]

// awaiter waits until a dialled peer completes a tunnel handshake, or fails when Station API's
// verdict on peer reports says none will.
type awaiter struct {
	handshakes func() (map[string]time.Time, error)
	ask        func(state json.RawMessage, handshakes map[string]time.Time) (propagation, error)
	say        func(string)
	now        func() time.Time
	sleep      func(time.Duration)
}

func (a awaiter) run(dialled map[string]bool, keepalive time.Duration) error {
	if len(dialled) == 0 {
		return nil
	}
	start := a.now()
	// Without Station API's answer the wait ends when the propagation has taken as long as it may.
	longest := nodeapi.KeyWindow + 2*keepalive + 15*time.Second
	var state json.RawMessage
	var said time.Time
	for {
		handshakes, err := a.handshakes()
		if err != nil {
			return err
		}
		if at := firstAnswer(handshakes, dialled); !at.IsZero() {
			a.say(fmt.Sprintf("a peer answered through the tunnel (handshake %s)", at.Local().Format("15:04:05")))
			return nil
		}
		answer, err := a.ask(state, handshakes)
		message, failure := heard(answer, err, a.now().Sub(start), longest)
		if failure != nil {
			return failure
		}
		if err == nil {
			state = answer.State
		}
		if a.now().Sub(said) >= 30*time.Second {
			said = a.now()
			a.say(message)
		}
		a.sleep(5 * time.Second)
	}
}

// firstAnswer is a handshake of a dialled peer, zero when none has answered.
func firstAnswer(handshakes map[string]time.Time, dialled map[string]bool) time.Time {
	for key, at := range handshakes {
		if dialled[key] && !at.IsZero() {
			return at
		}
	}
	return time.Time{}
}

// heard is what a round's answer from Station API has to say, or the failure that ends the wait.
func heard(answer propagation, err error, waited, longest time.Duration) (message string, failure error) {
	switch {
	case err == nil && answer.Failure != "":
		return "", errors.New(answer.Failure)
	case err == nil:
		return answer.Message, nil
	case waited > longest:
		return "", fmt.Errorf("no peer this machine dials has answered through the tunnel after %s, "+
			"and Station API cannot say why: %v", waited.Round(time.Second), err)
	}
	return "Station API does not answer (" + err.Error() + "); waiting for a handshake", nil
}

// Peers is --await-peers: the node of the document at configPath waits for the peers it dials.
func Peers(configPath string, key wgtypes.Key) error {
	from := config.Sources{Static: configPath}
	_, d, _, err := from.Read()
	if err != nil {
		return err
	}
	dialled := map[string]bool{}
	keepalive := 25 * time.Second
	for _, p := range d.Dialled() {
		dialled[p.PublicKey.String()] = true
		keepalive = max(keepalive, *p.PersistentKeepaliveInterval)
	}
	api := &stationapi.Client{Directory: filepath.Dir(configPath), Key: key}
	a := awaiter{
		handshakes: func() (map[string]time.Time, error) { return lastHandshakes(d.Interface) },
		ask: func(state json.RawMessage, handshakes map[string]time.Time) (verdict propagation, err error) {
			answer, err := api.Ask("/v1/network/propagation",
				&nodeapi.PropagationRequest[json.RawMessage]{State: state, Handshakes: handshakes})
			if err == nil && answer.Status != http.StatusOK {
				err = errors.New(answer.String())
			}
			if err == nil {
				err = json.Unmarshal(answer.Body, &verdict)
			}
			return verdict, err
		},
		say:   func(text string) { fmt.Println(time.Now().Format("15:04:05") + " " + text) },
		now:   time.Now,
		sleep: time.Sleep,
	}
	return a.run(dialled, keepalive)
}

// lastHandshakes are the interface's, by the peer's key.
func lastHandshakes(name string) (map[string]time.Time, error) {
	device, err := wireguard.Read(name)
	if err != nil {
		return nil, err
	}
	handshakes := map[string]time.Time{}
	for _, p := range device.Peers {
		handshakes[p.PublicKey.String()] = p.LastHandshakeTime
	}
	return handshakes, nil
}
