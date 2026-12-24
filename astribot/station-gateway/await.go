package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodeapi"
	"golang.zx2c4.com/wireguard/wgctrl/wgtypes"
)

// propagation is Station API's answer to a node that waits for its peers (/v1/network/propagation).
type propagation struct {
	State   json.RawMessage `json:"state"`
	Message string          `json:"message"`
	Failure string          `json:"failure"`
}

// propagationRequest asks for that answer. State is what the last answer gave to send back, the
// node's own handshakes are by the peer's key.
type propagationRequest struct {
	nodeapi.KeyProof
	State      json.RawMessage      `json:"state,omitempty"`
	Handshakes map[string]time.Time `json:"handshakes"`
}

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
	fallback := start.Add(nodeapi.KeyWindow + 2*keepalive + 15*time.Second)
	var state json.RawMessage
	said := time.Time{}
	for {
		handshakes, err := a.handshakes()
		if err != nil {
			return err
		}
		for key, at := range handshakes {
			if dialled[key] && !at.IsZero() {
				a.say(fmt.Sprintf("a peer answered through the tunnel (handshake %s)", at.Local().Format("15:04:05")))
				return nil
			}
		}
		answer, err := a.ask(state, handshakes)
		switch {
		case err != nil && a.now().After(fallback):
			return fmt.Errorf("no peer this machine dials has answered through the tunnel after %s, "+
				"and Station API cannot say why: %v", a.now().Sub(start).Round(time.Second), err)
		case err != nil:
			answer.Message = "Station API does not answer (" + err.Error() + "); waiting for a handshake"
		case answer.Failure != "":
			return errors.New(answer.Failure)
		default:
			state = answer.State
		}
		if a.now().Sub(said) >= 30*time.Second {
			said = a.now()
			a.say(answer.Message)
		}
		a.sleep(5 * time.Second)
	}
}

// awaitPeers is --await-peers: the node of the document at configPath waits for the peers it dials.
func awaitPeers(configPath string, key wgtypes.Key) error {
	from := sources{static: configPath}
	_, d, _, err := from.read()
	if err != nil {
		return err
	}
	dialled := map[string]bool{}
	keepalive := 25 * time.Second
	for _, p := range d.Peers {
		if p.Endpoint != "" {
			dialled[p.PublicKey] = true
			keepalive = max(keepalive, time.Duration(p.KeepaliveSeconds)*time.Second)
		}
	}
	api := &stationClient{directory: filepath.Dir(configPath), key: key}
	a := awaiter{
		handshakes: func() (map[string]time.Time, error) {
			device, err := readDevice(d.Interface)
			if err != nil {
				return nil, err
			}
			out := map[string]time.Time{}
			for _, p := range device.Peers {
				out[p.PublicKey.String()] = p.LastHandshakeTime
			}
			return out, nil
		},
		ask: func(state json.RawMessage, handshakes map[string]time.Time) (propagation, error) {
			url, status, data, err := api.ask("/v1/network/propagation", &propagationRequest{State: state, Handshakes: handshakes})
			if err != nil {
				return propagation{}, err
			}
			if status != http.StatusOK {
				return propagation{}, fmt.Errorf("Station API at %s answered %d", url, status)
			}
			var answer propagation
			return answer, json.Unmarshal(data, &answer)
		},
		say:   func(text string) { fmt.Println(time.Now().Format("15:04:05") + " " + text) },
		now:   time.Now,
		sleep: time.Sleep,
	}
	return a.run(dialled, keepalive)
}
