package rlarkctl

import (
	"fmt"
	"strconv"
	"strings"
)

// filling makes a body from the arguments after an operation's named ones, which usage shows.
type filling struct {
	usage string
	body  func([]string) (object, error)
}

var (
	labelsFilling      = &filling{"[key=value|key-...]", fillLabels}
	annotationsFilling = &filling{"[key=value|key-...]", fillAnnotations}
	taintsFilling      = &filling{"[key=value:effect...|-]", fillTaints}
	tagsFilling        = &filling{"[key=value[,value]...]", fillTags}
	machinesFilling    = &filling{"[machine[=number]...]", fillMachines}
)

// pairs reads key=value and key- (null: take it away).
func pairs(args []string) (object, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("give key=value, or key- to take a key away")
	}
	set := object{}
	for _, arg := range args {
		if key, value, ok := strings.Cut(arg, "="); ok {
			set[key] = value
		} else if key, ok := strings.CutSuffix(arg, "-"); ok {
			set[key] = nil
		} else {
			return nil, fmt.Errorf("%q is not key=value or key-", arg)
		}
	}
	return set, nil
}

func fillLabels(args []string) (object, error) {
	set, err := pairs(args)
	return object{"labels": set}, err
}

// fillTaints: the named taints are all the Node has afterwards, "-" none.
func fillTaints(args []string) (object, error) {
	taints := []any{}
	for _, arg := range args {
		if arg == "-" {
			continue
		}
		pair, effect, ok := strings.Cut(arg, ":")
		key, value, _ := strings.Cut(pair, "=")
		if !ok || key == "" {
			return nil, fmt.Errorf("%q is not key[=value]:effect", arg)
		}
		taints = append(taints, object{"key": key, "value": value, "effect": effect})
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("give key[=value]:effect, or - to take every taint away")
	}
	return object{"taints": taints}, nil
}

func fillAnnotations(args []string) (object, error) {
	set, err := pairs(args)
	return object{"metadata": object{"annotations": set}}, err
}

func fillTags(args []string) (object, error) {
	tags := []any{}
	for _, arg := range args {
		key, values, ok := strings.Cut(arg, "=")
		if !ok {
			return nil, fmt.Errorf("%q is not key=value[,value]", arg)
		}
		tags = append(tags, object{"key": key, "values": strings.Split(values, ",")})
	}
	return object{"spec": object{"tags": tags}}, nil
}

func fillMachines(args []string) (object, error) {
	machines := []any{}
	for _, arg := range args {
		name, number, numbered := strings.Cut(arg, "=")
		machine := object{"name": name}
		if numbered {
			n, err := strconv.Atoi(number)
			if err != nil {
				return nil, fmt.Errorf("%q: the number after = is not a number", arg)
			}
			machine["number"] = n
		}
		machines = append(machines, machine)
	}
	if len(machines) == 0 {
		return nil, fmt.Errorf("name the machines to join")
	}
	return object{"machines": machines}, nil
}
