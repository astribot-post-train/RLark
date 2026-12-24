// Package rlarkctl holds our rlarkctl commands: release, station register, and the console's API as commands.
package rlarkctl

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// Commands are our rlarkctl commands, added to its root.
func Commands() []*cobra.Command {
	commands := append(apiCommands(), releaseCommand())
	for _, cmd := range commands {
		hideUsageAtWork(cmd)
	}
	return commands
}

// options are the flags every API command has.
type options struct {
	target
	output  string
	yes     bool
	selects []string
}

// apiCommands are login, api, wait and the groups of operations and composites.
func apiCommands() []*cobra.Command {
	o := &options{}
	var commands []*cobra.Command
	for _, group := range groups() {
		cmd := &cobra.Command{Use: group.name, Short: group.short}
		o.flags(cmd)
		list := group.list()
		for _, op := range group.operations {
			cmd.AddCommand(o.command(group.name, op, list))
		}
		for _, composite := range group.composites {
			cmd.AddCommand(composite(o, list))
		}
		commands = append(commands, cmd)
	}
	return append(commands, loginCommand(&o.target), logoutCommand(), o.apiCommand(), o.waitCommand())
}

// hideUsageAtWork: what fails once a command runs is not a mistake in its command line, whose usage would hide it.
func hideUsageAtWork(cmd *cobra.Command) {
	for _, below := range cmd.Commands() {
		hideUsageAtWork(below)
	}
	if work := cmd.RunE; work != nil {
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			cmd.SilenceUsage = true
			return work(cmd, args)
		}
	}
}

func (o *options) flags(cmd *cobra.Command) {
	flags := cmd.PersistentFlags()
	o.target.flags(flags)
	flags.StringVarP(&o.output, "output", "o", "table", "table, json or yaml")
	flags.BoolVarP(&o.yes, "yes", "y", false, "Do it without asking")
}

// api makes a command's RunE of what it does with the client of the API.
func (o *options) api(do func(cmd *cobra.Command, c *client, args []string) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		c, err := o.client()
		if err != nil {
			return err
		}
		return do(cmd, c, args)
	}
}

// confirm says what is about to happen and goes on at yes; nothing is asked of a program, which must say --yes.
func (o *options) confirm(cmd *cobra.Command, what string) error {
	fmt.Fprintln(cmd.ErrOrStderr(), what)
	if o.yes {
		return nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("not done: there is no terminal to ask at; add --yes")
	}
	fmt.Fprint(cmd.ErrOrStderr(), "yes to go on: ")
	if answer, _ := bufio.NewReader(os.Stdin).ReadString('\n'); strings.TrimSpace(answer) != "yes" {
		return errors.New("not done")
	}
	return nil
}
