package rlarkctl

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/pflag"
)

// config is what rlarkctl login stores: where the console or the Gateway is and the token it takes there. The file is
// its owner's only.
type config struct {
	URL       string `json:"url"`
	Token     string `json:"token,omitempty"`
	User      string `json:"user,omitempty"`
	Role      string `json:"role,omitempty"`
	ExpiresAt string `json:"expiresAt,omitempty"`
}

func configPath() (string, error) {
	if file := os.Getenv("RLARKCTL_CONFIG"); file != "" {
		return file, nil
	}
	dir, err := os.UserConfigDir()
	return filepath.Join(dir, "rlarkctl", "config.json"), err
}

func loadConfig() (config, error) {
	var stored config
	file, err := configPath()
	if err != nil {
		return stored, err
	}
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) {
		return stored, nil
	}
	if err != nil {
		return stored, err
	}
	if info.Mode().Perm()&0o077 != 0 {
		return stored, fmt.Errorf("%s holds a token and others may read it: chmod 600 it", file)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return stored, err
	}
	return stored, json.Unmarshal(data, &stored)
}

func (c config) save() error {
	file, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// CreateTemp makes the file 0600, whatever the umask.
	temporary, err := os.CreateTemp(filepath.Dir(file), ".config-*")
	if err != nil {
		return err
	}
	_, err = temporary.Write(data)
	if err = errors.Join(err, temporary.Close()); err != nil {
		return errors.Join(err, os.Remove(temporary.Name()))
	}
	return os.Rename(temporary.Name(), file)
}

// target is where the commands go, by --url and --token-file, then RLARKCTL_URL and RLARKCTL_TOKEN, then the config.
type target struct{ url, tokenFile string }

func (t *target) flags(fs *pflag.FlagSet) {
	fs.StringVar(&t.url, "url", "", "The console's or the Gateway's address (or RLARKCTL_URL; default the one logged in to)")
	fs.StringVar(&t.tokenFile, "token-file", "",
		"A file with the token, e.g. a service account's (or RLARKCTL_TOKEN; default the login's)")
}

// address has no slash at its end, and so none is stored: the API's paths begin with one.
func (t *target) address(stored config) string {
	return strings.TrimRight(cmp.Or(t.url, os.Getenv("RLARKCTL_URL"), stored.URL), "/")
}

func (t *target) client() (*client, error) {
	stored, err := loadConfig()
	if err != nil {
		return nil, err
	}
	address := t.address(stored)
	if address == "" {
		return nil, errors.New("no address: rlarkctl login --url http://<console>, or --url")
	}
	token := os.Getenv("RLARKCTL_TOKEN")
	// The login's token is for the address logged in to only.
	ofLogin := address == stored.URL
	switch {
	case t.tokenFile != "":
		data, err := os.ReadFile(t.tokenFile)
		if err != nil {
			return nil, err
		}
		token = strings.TrimSpace(string(data))
	case token == "" && ofLogin:
		token = stored.Token
	}
	return newClient(address, token)
}
