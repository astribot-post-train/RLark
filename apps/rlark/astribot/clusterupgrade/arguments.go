package clusterupgrade

import "strings"

// Argument is the value of the flag name in args, given as name=value or as name value; "" unless it is given exactly
// once.
func Argument(args []string, name string) string {
	_, value := argument(args, name)
	return value
}

// SetArgument gives the flag name in args another value, in the form it is given; false when it is not given exactly
// once.
func SetArgument(args []string, name, value string) bool {
	at, _ := argument(args, name)
	if at < 0 {
		return false
	}
	if strings.HasPrefix(args[at], name+"=") {
		value = name + "=" + value
	}
	args[at] = value
	return true
}

// argument is where args hold the flag's value, and the value; the index is -1 unless the flag is given exactly once.
func argument(args []string, name string) (int, string) {
	index, value := -1, ""
	for i, arg := range args {
		at, candidate := i, ""
		if joined, found := strings.CutPrefix(arg, name+"="); found {
			candidate = joined
		} else if arg == name && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
			at, candidate = i+1, args[i+1]
		} else {
			continue
		}
		if index >= 0 {
			return -1, ""
		}
		index, value = at, candidate
	}
	return index, value
}
