package rlarkctl

import (
	"fmt"
	"strconv"
	"strings"
)

// filling makes a body from the arguments after an operation's named ones, which usage shows.
type filling struct {
	usage string
	body  func([]string) (map[string]any, error)
}

var (
	labelsFilling      = &filling{"[key=value|key-...]", fillLabels}
	annotationsFilling = &filling{"[key=value|key-...]", fillAnnotations}
	taintsFilling      = &filling{"[key=value:effect...|-]", fillTaints}
	tagsFilling        = &filling{"[key=value[,value]...]", fillTags}
	machinesFilling    = &filling{"[machine[=number]...]", fillMachines}
)

// pairs reads key=value and key- (null: take it away).
func pairs(args []string) (map[string]any, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("give key=value, or key- to take a key away")
	}
	set := map[string]any{}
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

func fillLabels(args []string) (map[string]any, error) {
	set, err := pairs(args)
	return map[string]any{"labels": set}, err
}

// fillTaints: the named taints are all the Node has afterwards, "-" none.
func fillTaints(args []string) (map[string]any, error) {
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
		taints = append(taints, map[string]any{"key": key, "value": value, "effect": effect})
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("give key[=value]:effect, or - to take every taint away")
	}
	return map[string]any{"taints": taints}, nil
}

func fillAnnotations(args []string) (map[string]any, error) {
	set, err := pairs(args)
	return map[string]any{"metadata": map[string]any{"annotations": set}}, err
}

func fillTags(args []string) (map[string]any, error) {
	tags := []any{}
	for _, arg := range args {
		key, values, ok := strings.Cut(arg, "=")
		if !ok {
			return nil, fmt.Errorf("%q is not key=value[,value]", arg)
		}
		tags = append(tags, map[string]any{"key": key, "values": strings.Split(values, ",")})
	}
	return map[string]any{"spec": map[string]any{"tags": tags}}, nil
}

func fillMachines(args []string) (map[string]any, error) {
	machines := []any{}
	for _, arg := range args {
		name, number, numbered := strings.Cut(arg, "=")
		machine := map[string]any{"name": name}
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
	return map[string]any{"machines": machines}, nil
}
