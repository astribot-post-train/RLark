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
		quietAtWork(cmd)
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

// apiCommands are login, api, wait and the groups of operations and composites. station register, which does not go
// through the API, is under the same station as the records.
func apiCommands() []*cobra.Command {
	o := &options{}
	byGroup := map[string]*cobra.Command{}
	lists := map[string]operation{}
	var commands []*cobra.Command
	for _, group := range groups() {
		cmd := &cobra.Command{Use: group.name, Short: group.short}
		o.flags(cmd)
		list := group.list()
		for _, op := range group.operations {
			cmd.AddCommand(o.command(group.name, op, list))
		}
		byGroup[group.name], lists[group.name] = cmd, list
		commands = append(commands, cmd)
	}
	o.addComposites(byGroup, lists)
	return append(commands, loginCommand(&o.target), logoutCommand(), o.apiCommand(), o.waitCommand())
}

// addComposites adds the commands that take more than one request, or none of the table's kind, to their groups.
func (o *options) addComposites(byGroup map[string]*cobra.Command, lists map[string]operation) {
	robots := lists["robot"]
	byGroup["job"].AddCommand(o.jobWait(lists["job"]), o.jobCleanStart(lists["job"]), o.jobLogs())
	byGroup["pod"].AddCommand(o.podTerminal(), o.podUpload(), o.podDownload())
	byGroup["node"].AddCommand(o.nodeRemove(lists["node"]))
	byGroup["robot"].AddCommand(
		o.robotPower(robots), o.robotStopMove(robots), o.robotTakeover(robots), o.robotReturn(robots), o.robotReboot())
	byGroup["station"].AddCommand(stationRegister())
	byGroup["network"].AddCommand(o.networkRelay(), o.networkDiscovery())
	byGroup["addon"].AddCommand(o.addonConfigure())
	byGroup["storage"].AddCommand(o.storageUpload(), o.storageDownload())
	byGroup["sshkey"].AddCommand(o.sshKeyDelete())
	byGroup["user"].AddCommand(o.userDisabled("disable", true), o.userDisabled("enable", false))
}

// quietAtWork: what fails once a command runs is not a mistake in its command line, whose usage would hide it.
func quietAtWork(cmd *cobra.Command) {
	for _, below := range cmd.Commands() {
		quietAtWork(below)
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
