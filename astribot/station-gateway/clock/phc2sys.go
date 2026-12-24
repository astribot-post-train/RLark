package clock

import (
	"os"
	"path/filepath"
	"strings"
)

// hardwareClockOf returns the PTP device (/dev/ptp*) for the -s interface of any phc2sys
// command line (NUL-separated arguments) in commands.
func hardwareClockOf(commands []string, glob func(string) ([]string, error)) string {
	for _, command := range commands {
		arguments := strings.Split(command, "\x00")
		if filepath.Base(arguments[0]) != "phc2sys" {
			continue
		}
		for i, link := range arguments[1:] {
			if arguments[i] != "-s" { // the argument before link
				continue
			}
			if found, _ := glob("/sys/class/net/" + link + "/device/ptp/ptp*"); len(found) > 0 {
				return "/dev/" + filepath.Base(found[0])
			}
		}
	}
	return ""
}

// clockWriters is how many phc2sys among these command lines set the system
// clock. The sudo that started one carries its arguments too; only argv[0]
// tells them apart.
func clockWriters(commands []string) int {
	writers := 0
	for _, command := range commands {
		name, rest, _ := strings.Cut(command, "\x00")
		if filepath.Base(name) == "phc2sys" && strings.Contains("\x00"+rest, "\x00-c\x00CLOCK_REALTIME\x00") {
			writers++
		}
	}
	return writers
}

func commandLines() []string {
	var commands []string
	paths, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, path := range paths {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			commands = append(commands, string(data))
		}
	}
	return commands
}
