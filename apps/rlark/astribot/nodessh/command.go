package nodessh

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Run runs a command and answers what it printed, both streams. A command
// still running when ctx ends is given up by closing client.
func Run(ctx context.Context, client *ssh.Client, command string, stdin io.Reader) (string, error) {
	defer context.AfterFunc(ctx, func() { _ = client.Close() })()
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()
	session.Stdin = stdin
	output, err := session.CombinedOutput(command)
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	return string(output), err
}

// sudoMark is the line between the password and what the command reads.
const sudoMark = "--rlark-stdin--"

// skipPassword is the shell script that reads past the mark and runs its arguments.
const skipPassword = `while IFS= read -r line; do [ "$line" = ` + sudoMark + ` ] && break; done; exec "$@"`

// Sudo is the prefix that runs a command as root for user: sudo reads the
// password from its standard input (SudoInput). A sudo that asks for none
// leaves the password there, so the command starts past the mark. root needs none.
func Sudo(user string) string {
	if user == "root" {
		return ""
	}
	return "sudo -S -p '' sh -c " + Quote(skipPassword) + " sh "
}

// SudoInput is what sudo reads the password from; the caller clears it.
func SudoInput(password []byte) []byte {
	return append(append([]byte{}, password...), "\n"+sudoMark+"\n"...)
}

// SudoStdin is the standard input of a command run with Sudo: input
// (SudoInput, which the caller clears) first, for sudo, then what the command
// itself reads (nil for nothing).
func SudoStdin(user string, input []byte, stdin io.Reader) io.Reader {
	if user == "root" {
		return stdin
	}
	if stdin == nil {
		return bytes.NewReader(input)
	}
	return io.MultiReader(bytes.NewReader(input), stdin)
}

// CheckSudo says whether user may run commands as root with the password.
func CheckSudo(ctx context.Context, client *ssh.Client, user string, password []byte) *Error {
	if user == "root" {
		return nil
	}
	input := SudoInput(password)
	defer clear(input)
	output, err := Run(ctx, client, Sudo(user)+"true", bytes.NewReader(input))
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return &Error{SSHFailure, fmt.Errorf("sudo on the machine did not answer: %v", err)}
	}
	if strings.Contains(output, "incorrect password") || strings.Contains(output, "Sorry, try again") {
		return &Error{SudoPasswordRejected, fmt.Errorf("sudo on the machine does not take the login password of %s", user)}
	}
	return &Error{NoSudo, fmt.Errorf("%s may not use sudo on the machine: %s", user, strings.TrimSpace(output))}
}

// Follow runs a command and hands each line it prints to line, until it
// ends; stdin is what it reads (SudoStdin for one run with Sudo). A command
// still running when ctx ends is given up by closing client.
func Follow(ctx context.Context, client *ssh.Client, command string, stdin io.Reader, line func(string)) error {
	defer context.AfterFunc(ctx, func() { _ = client.Close() })()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdin = stdin
	stdout, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	if err := session.Start(command); err != nil {
		return err
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(nil, 1<<20) // progress bars print long lines
	for scanner.Scan() {
		line(scanner.Text())
	}
	// Waiting after a failed read would block: nothing reads the command's output any more.
	err = scanner.Err()
	if err == nil {
		err = session.Wait()
	}
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// Quote is text as one word of the shell.
func Quote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
}
