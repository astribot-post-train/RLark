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
	return append(apiCommands(), releaseCommand())
}

// options are the flags every API command has.
type options struct {
	target
	output  string
	yes     bool
	selects []string
}

// apiCommands are login, api, wait and the groups of operations and composites. station register, which does not go
// through the API, is under the same station as the records.
func apiCommands() []*cobra.Command {
	o := &options{}
	byGroup := map[string]*cobra.Command{"station": stationCommand()}
	var commands []*cobra.Command
	for _, group := range groups {
		cmd, ok := byGroup[group.name]
		if !ok {
			cmd = &cobra.Command{Use: group.name}
			byGroup[group.name] = cmd
		}
		cmd.Short = group.short
		o.flags(cmd)
		commands = append(commands, cmd)
	}
	lists := map[string]operation{}
	for _, op := range operations() {
		if _, verb, _ := strings.Cut(op.use, " "); verb == "list" {
			lists[strings.Fields(op.use)[0]] = op
		}
	}
	for _, op := range operations() {
		group := strings.Fields(op.use)[0]
		byGroup[group].AddCommand(o.command(op, lists[group]))
	}
	o.addComposites(byGroup, lists)
	commands = append(commands, loginCommand(&o.target), logoutCommand(), o.apiCommand(), o.waitCommand())
	for _, cmd := range commands {
		quiet(cmd)
	}
	return commands
}

// addComposites adds the commands that take more than one request, or none of the table's kind, to their groups.
func (o *options) addComposites(byGroup map[string]*cobra.Command, lists map[string]operation) {
	byGroup["job"].AddCommand(o.jobWait(lists["job"]), o.jobCleanStart(lists["job"]), o.jobLogs())
	byGroup["pod"].AddCommand(o.podTerminal(), o.podUpload(), o.podDownload())
	byGroup["node"].AddCommand(o.nodeRemove(lists["node"]))
	byGroup["robot"].AddCommand(o.robotPower(lists["robot"]), o.robotStopMove(lists["robot"]), o.robotHolder("takeover", "rlark", lists["robot"]),
		o.robotHolder("return", "vendor", lists["robot"]), o.robotReboot())
	byGroup["network"].AddCommand(o.networkRelay(), o.networkDiscovery())
	byGroup["addon"].AddCommand(o.addonConfigure())
	byGroup["storage"].AddCommand(o.storageUpload(), o.storageDownload())
	byGroup["sshkey"].AddCommand(o.sshKeyDelete())
	byGroup["user"].AddCommand(o.userDisabled("disable", true), o.userDisabled("enable", false))
}

// quiet: what the server refuses is not a mistake in the command line, whose usage would hide it.
func quiet(cmd *cobra.Command) {
	cmd.SilenceUsage = true
	for _, below := range cmd.Commands() {
		quiet(below)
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
