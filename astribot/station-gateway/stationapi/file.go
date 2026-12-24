package stationapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/nodefile"
)

// pointer is station-api.json beside the service's configuration: Station
// API's address and the file beside it that holds its CA. The installer lays
// both on a new machine, the keeper on every machine its pod runs on.
type pointer struct {
	URL string `json:"url"`
	CA  string `json:"ca"`
}

// FileName is the pointer's, in the directory of the service's configuration.
const FileName = "station-api.json"

// ErrNoFile is a node that has no station-api.json: it asks nothing.
var ErrNoFile = errors.New(FileName + " is not there")

// read returns the address station-api.json of the directory names, and the CA.
func read(directory string) (string, []byte, error) {
	data, err := os.ReadFile(filepath.Join(directory, FileName))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil, ErrNoFile
	}
	var at pointer
	if err == nil {
		err = json.Unmarshal(data, &at)
	}
	var ca []byte
	if err == nil {
		ca, err = os.ReadFile(filepath.Join(directory, at.CA))
	}
	if err != nil {
		return "", nil, fmt.Errorf("%s is not usable: %v", FileName, err)
	}
	return at.URL, ca, nil
}

// Source is what the keeper's pod was given of Station API, and the
// directory of the service's configuration to keep it in.
type Source struct{ Directory, URL, CAFile string }

// Store keeps station-api.json and its CA (written first) beside the service's
// configuration, so a machine installed earlier or whose Station API moved
// gets them with the DaemonSet.
func (s Source) Store() error {
	ca, err := os.ReadFile(s.CAFile)
	if err != nil {
		return err
	}
	if _, err := nodefile.Store(filepath.Join(s.Directory, "ca.crt"), ca, 0644); err != nil {
		return err
	}
	data, _ := json.Marshal(pointer{URL: s.URL, CA: "ca.crt"})
	_, err = nodefile.Store(filepath.Join(s.Directory, FileName), append(data, '\n'), 0644)
	return err
}
