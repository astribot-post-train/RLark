package main

import "log"

// lastSaid is the state a loop last logged: a round logs its state only when it is another.
type lastSaid string

func (l *lastSaid) say(prefix, state string) {
	if state != string(*l) {
		*l = lastSaid(state)
		log.Print(prefix + state)
	}
}
