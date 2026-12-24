// Package statelog logs what a loop finds when it changes, not with every round.
package statelog

import "log"

// Last is the state a loop last logged: a round logs its state only when it is another.
type Last string

func (l *Last) Say(prefix, state string) {
	if state != string(*l) {
		*l = Last(state)
		log.Print(prefix + state)
	}
}
