package nodeadmission

import (
	"embed"
	"strings"
	"text/template"
)

//go:embed scripts/*.tmpl
var scriptFiles embed.FS

// scripts are the commands and scripts a joining machine runs, each filled with the values named in it.
var scripts = template.Must(
	template.New("scripts").Funcs(template.FuncMap{"join": strings.Join}).ParseFS(scriptFiles, "scripts/*.tmpl"))

// codeValues are what every line of a code names: Station API's host and port, the digest of its CA and the code.
type codeValues struct{ StationAPI, CADigest, Code string }

func renderScript(name string, values any) (string, error) {
	var text strings.Builder
	err := scripts.ExecuteTemplate(&text, name, values)
	return text.String(), err
}
