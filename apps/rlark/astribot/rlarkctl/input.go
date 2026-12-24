package rlarkctl

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
	"sigs.k8s.io/yaml"
)

func readFile(cmd *cobra.Command, path string) ([]byte, error) {
	if path == "-" {
		return io.ReadAll(cmd.InOrStdin())
	}
	return os.ReadFile(path)
}

// readRaw is --data as it is, or the --file it names (-: standard input).
func readRaw(cmd *cobra.Command, data, file string) ([]byte, error) {
	if file == "" {
		return []byte(data), nil
	}
	return readFile(cmd, file)
}

func readBody(cmd *cobra.Command, data, file string) (map[string]any, error) {
	if data == "" && file == "" {
		if cmd.Flags().Changed("data") || cmd.Flags().Changed("file") {
			return nil, errors.New("the body is empty")
		}
		return nil, nil
	}
	raw, err := readRaw(cmd, data, file)
	if err == nil {
		raw, err = yaml.YAMLToJSON(raw)
	}
	if err != nil {
		return nil, err
	}
	body, ok := decode(raw).(map[string]any)
	if !ok {
		return nil, errors.New("the body is not an object")
	}
	return body, nil
}

func readSecret(cmd *cobra.Command, p parameter, file string) (string, error) {
	if file != "" {
		data, err := os.ReadFile(file)
		return strings.TrimRight(string(data), "\r\n"), err
	}
	if !p.required {
		return "", nil
	}
	return askSecret(cmd, p.path, "--"+p.fileFlag())
}

// askSecret reads what is typed without showing it.
func askSecret(cmd *cobra.Command, name, instead string) (string, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s is typed at a terminal, or comes from %s", name, instead)
	}
	fmt.Fprint(cmd.ErrOrStderr(), name+": ")
	typed, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(cmd.ErrOrStderr())
	return string(typed), err
}
