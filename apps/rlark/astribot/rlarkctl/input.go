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

// readRaw is --data as it is, or what the --file has; nil when neither is there.
func readRaw(cmd *cobra.Command, data, file string) ([]byte, error) {
	switch {
	case file != "":
		return readFile(cmd, file)
	case data != "":
		return []byte(data), nil
	}
	return nil, nil
}

// thirdArgument is the last argument of a command that takes two or three.
func thirdArgument(args []string, otherwise string) string {
	if len(args) == 3 {
		return args[2]
	}
	return otherwise
}

func readBody(cmd *cobra.Command, data, file string) (object, error) {
	raw, err := readRaw(cmd, data, file)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		if cmd.Flags().Changed("data") || cmd.Flags().Changed("file") {
			return nil, errors.New("the body is empty")
		}
		return nil, nil
	}
	if raw, err = yaml.YAMLToJSON(raw); err != nil {
		return nil, err
	}
	body, ok := decode(raw).(object)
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
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("%s is typed at a terminal, or comes from --%s", p.path, p.fileFlag())
	}
	return askSecret(cmd, p.path)
}

// askSecret reads what is typed at the terminal without showing it.
func askSecret(cmd *cobra.Command, name string) (string, error) {
	fmt.Fprint(cmd.ErrOrStderr(), name+": ")
	typed, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(cmd.ErrOrStderr())
	return string(typed), err
}
