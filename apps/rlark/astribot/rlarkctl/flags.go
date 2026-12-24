package rlarkctl

import (
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var wordStart = regexp.MustCompile(`([a-z0-9])([A-Z])`)

func (p parameter) flag() string {
	parts := segments(p.path)
	name := wordStart.ReplaceAllString(parts[len(parts)-1], "$1-$2")
	return strings.ToLower(strings.ReplaceAll(name, "_", "-"))
}

// fileFlag is a secret's flag: it names a file with the value.
func (p parameter) fileFlag() string { return p.flag() + "-file" }

// commandFlags are the flags of an operation's command: values are those of its query, body fields and secrets by flag.
type commandFlags struct {
	values          map[string]*string
	data, file, out string
	all, follow     bool
	timeout         time.Duration
}

// value is a flag's; "" of a flag the operation does not have.
func (f *commandFlags) value(flag string) string {
	if value, ok := f.values[flag]; ok {
		return *value
	}
	return ""
}

func defineFlags(cmd *cobra.Command, op operation) *commandFlags {
	f := &commandFlags{values: map[string]*string{}}
	define := func(p parameter, usage string) {
		if p.ofNode != nil {
			usage += " (default: the Node's)"
		}
		f.values[p.flag()] = cmd.Flags().String(p.flag(), p.value, usage)
	}
	for _, p := range op.query {
		define(p, "Query parameter "+p.path)
		if p.required {
			_ = cmd.MarkFlagRequired(p.flag())
		}
	}
	for _, p := range op.body.fields {
		define(p, fieldUsage(p))
	}
	for _, p := range op.body.secrets {
		usage := "A file with " + p.path
		if p.required {
			usage += " (else it is asked for at the terminal)"
		}
		f.values[p.fileFlag()] = cmd.Flags().String(p.fileFlag(), "", usage)
	}
	f.defineShared(cmd, op)
	return f
}

func fieldUsage(p parameter) string {
	usage := "Body field " + p.path
	switch p.kind {
	case listField:
		usage += " (a,b,…)"
	case mapField:
		usage += " (key=value,…)"
	case numberField, boolField:
		usage += " (" + string(p.kind) + ")"
	}
	if p.required {
		usage += ", required here or in the body"
	}
	return usage
}

func bodyFlags(cmd *cobra.Command, data, file *string, dataUsage, fileUsage string) {
	cmd.Flags().StringVarP(data, "data", "d", "", dataUsage)
	cmd.Flags().StringVarP(file, "file", "f", "", fileUsage)
	cmd.MarkFlagsMutuallyExclusive("data", "file")
}

// defineShared defines the flags that operations of one kind share: the whole body, where the answer goes, every
// cluster, and the waiting.
func (f *commandFlags) defineShared(cmd *cobra.Command, op operation) {
	flags := cmd.Flags()
	if op.body.fields != nil || op.body.whole {
		bodyFlags(cmd, &f.data, &f.file, "The body, JSON or YAML; the flags' fields are put into it",
			"A file with the body, JSON or YAML (-: standard input)")
	}
	if op.body.whole {
		cmd.MarkFlagsOneRequired("data", "file")
	}
	if op.answer.kind == sealedAnswer || op.answer.kind == rawAnswer {
		flags.StringVar(&f.out, "out", "", "The file the answer goes to (-: the terminal)")
	}
	if op.answer.kind == sealedAnswer {
		_ = cmd.MarkFlagRequired("out")
	}
	if op.body.everyCluster != "" {
		flags.BoolVar(&f.all, "all", false, "Every cluster there is, instead of naming them")
	}
	if op.wait != nil {
		flags.BoolVar(&f.follow, "wait", false, "Wait until it is done")
		flags.DurationVar(&f.timeout, "timeout", 30*time.Minute, "How long to wait")
	}
}
