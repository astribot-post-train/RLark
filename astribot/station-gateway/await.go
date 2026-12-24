package main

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
		ask: func(state json.RawMessage, handshakes map[string]time.Time) (propagation, error) {
			return askPropagation(api, state, handshakes)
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

func askPropagation(api *stationapi.Client, state json.RawMessage, handshakes map[string]time.Time) (propagation, error) {
	request := &nodeapi.PropagationRequest[json.RawMessage]{State: state, Handshakes: handshakes}
	answer, err := api.Ask("/v1/network/propagation", request)
	if err != nil {
		return propagation{}, err
	}
	if answer.Status != http.StatusOK {
		return propagation{}, errors.New(answer.String())
	}
	var verdict propagation
	err = json.Unmarshal(answer.Body, &verdict)
	return verdict, err
}
