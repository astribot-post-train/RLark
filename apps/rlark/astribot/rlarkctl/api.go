package rlarkctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"
)

// apiCommand reaches every route of the API, the ones without a command too.
func (o *options) apiCommand() *cobra.Command {
	var data, file, contentType, out string
	var query []string
	cmd := &cobra.Command{
		Use: "api <METHOD> <path>", Short: "Make any request of the API", Args: cobra.ExactArgs(2),
		Long: `Make any request of the API with the login's token. The answer is written as it comes, a stream line by line; JSON is
indented at the end of it with -o json and converted with -o yaml. Every method but GET is asked about first. A request that
moves a robot at once (robots/pose) is refused; one that sets its robot-pose to home is not, and the robot then moves by itself once it is idle and ready.`,
		Example: `  rlarkctl api GET /api/v1/rlinf.io/v1alpha1/jobs -q labelSelector=team=a -o json
  rlarkctl api PATCH /api/v1/rlinf.io/v1alpha1/jobs/<name> -d '{"spec":{"suspended":true}}'
  rlarkctl api GET /api/v1/station/node-events`,
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			method, address := strings.ToUpper(args[0]), args[1]
			parameters := url.Values{}
			for _, q := range query {
				key, value, ok := strings.Cut(q, "=")
				if !ok {
					return fmt.Errorf("-q %q is not key=value", q)
				}
				parameters.Add(key, value)
			}
			if len(parameters) > 0 && strings.Contains(address, "?") {
				return fmt.Errorf("give the query in the path or with -q, not both")
			}
			var body io.Reader
			if data != "" || file != "" {
				var raw []byte
				if path, ok := strings.CutPrefix(data, "@"); ok {
					raw, err = readFile(cmd, path)
				} else {
					raw, err = readRaw(cmd, data, file)
				}
				if err == nil && contentType == "application/json" {
					raw, err = yaml.YAMLToJSON(raw)
				}
				if err != nil {
					return err
				}
				body = bytes.NewReader(raw)
			} else {
				contentType = ""
			}
			// A path does not say what it costs to call it: only reading is taken to cost nothing.
			if method != "GET" {
				if err := o.confirm(cmd, method+" "+withQuery(address, parameters)); err != nil {
					return err
				}
			}
			return writeOut(cmd, out, method != "GET", func() (io.ReadCloser, error) {
				response, err := c.send(cmd.Context(), method, withQuery(address, parameters), contentType, body)
				if err != nil {
					return nil, err
				}
				if o.output == "table" {
					return response.Body, nil
				}
				defer response.Body.Close()
				raw, err := io.ReadAll(response.Body)
				if err != nil {
					return nil, err
				}
				raw, err = convertAnswer(raw, o.output)
				return io.NopCloser(bytes.NewReader(raw)), err
			})
		},
	}
	o.flags(cmd)
	cmd.PersistentFlags().Lookup("output").Usage = "As it comes, or json or yaml"
	cmd.Flags().StringVarP(&data, "data", "d", "", "The body: JSON or YAML, @file, or @- for standard input")
	cmd.Flags().StringVarP(&file, "file", "f", "", "A file with the body, JSON or YAML (-: standard input)")
	cmd.MarkFlagsMutuallyExclusive("data", "file")
	cmd.Flags().StringArrayVarP(&query, "query", "q", nil, "A parameter of the query, key=value (repeatable)")
	cmd.Flags().StringVar(&contentType, "content-type", "application/json", "The body's type; one of another type is sent as it is")
	cmd.Flags().StringVar(&out, "out", "", "A new file for the answer, readable by its owner only")
	return cmd
}

// convertAnswer keeps the server's own JSON, only indented (-o json) or converted (-o yaml), so the key order holds.
func convertAnswer(raw []byte, output string) ([]byte, error) {
	if output == "yaml" {
		return yaml.JSONToYAML(raw)
	}
	var indented bytes.Buffer
	err := json.Indent(&indented, raw, "", "  ")
	return append(indented.Bytes(), '\n'), err
}
