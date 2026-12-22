package rlarkctl

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
)

func storagePath(class string) string { return "/api/v1/storage/storageclass/" + url.PathEscape(class) }

func (o *options) storageUpload() *cobra.Command {
	var prefix string
	cmd := &cobra.Command{
		Use: "upload <class> <file>...", Short: "Put files into a storage under --prefix (the console takes 500 MB a file)", Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			var files []picked
			keys := map[string]string{}
			for _, name := range args[1:] {
				key := prefix + filepath.Base(name)
				if other, taken := keys[key]; taken {
					return fmt.Errorf("%s and %s would both be %s", other, name, key)
				}
				keys[key] = name
				files = append(files, picked{name: name, shown: name + " as " + key})
			}
			if err := o.confirm(cmd, "Put into the storage "+args[0]+":"+shown(files)+"\nA file there of the same key is replaced."); err != nil {
				return err
			}
			return inTurn(files, func(target picked) error {
				file, err := os.Open(target.name)
				if err != nil {
					return err
				}
				key := prefix + filepath.Base(target.name)
				// The file is written into the request as it is sent.
				body, parts := io.Pipe()
				form := multipart.NewWriter(parts)
				go func() {
					part, err := form.CreateFormFile("file", key)
					if err == nil {
						_, err = io.Copy(part, file)
					}
					parts.CloseWithError(errors.Join(err, form.Close()))
				}()
				response, err := c.send(cmd.Context(), http.MethodPost, storagePath(args[0])+"/upload", form.FormDataContentType(), body)
				_ = body.Close()
				_ = file.Close()
				if err != nil {
					return err
				}
				_ = response.Body.Close()
				fmt.Fprintln(cmd.OutOrStdout(), "uploaded", key)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&prefix, "prefix", "", "What goes before the files' names, such as models/")
	return cmd
}

// storageDownload gets a file by the signed address the Gateway gives for it, to which no token is sent. What came of a
// file whose download broke off or was interrupted is removed.
func (o *options) storageDownload() *cobra.Command {
	return &cobra.Command{
		Use: "download <class> <key> [file]", Short: "Get a file out of a storage", Args: cobra.RangeArgs(2, 3),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			answer, err := c.call(cmd.Context(), http.MethodGet, storagePath(args[0])+fillPath("/object/{key...}?expire=3600", func(string) string { return args[1] }), nil)
			if err != nil {
				return err
			}
			out := path.Base(args[1])
			if len(args) == 3 {
				out = args[2]
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			var response *http.Response
			err = writeOut(cmd, out, false, func() (io.ReadCloser, error) {
				request, err := http.NewRequestWithContext(ctx, http.MethodGet, text(answer, "url"), nil)
				if err == nil {
					response, err = http.DefaultClient.Do(request)
				}
				// The errors name the address, whose signature lets anyone get the file.
				var named *url.Error
				if errors.As(err, &named) {
					return nil, fmt.Errorf("get the file from the storage: %w", named.Err)
				}
				if err != nil {
					return nil, err
				}
				if response.StatusCode != http.StatusOK {
					_ = response.Body.Close()
					return nil, fmt.Errorf("the storage answered %s", response.Status)
				}
				return response.Body, nil
			})
			// With no response, out may be a file that was there before.
			if err != nil && response != nil && out != "-" {
				_ = os.Remove(out)
			}
			return err
		},
	}
}

// sshKeyDelete deletes a key by what it is: the API deletes by a position, which moves when another key goes.
func (o *options) sshKeyDelete() *cobra.Command {
	return &cobra.Command{
		Use: "delete <user> <public key or its file>", Short: "Delete a user's public key", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[1]
			if data, err := os.ReadFile(key); err == nil {
				key = string(data)
			}
			words := strings.Fields(key)
			if len(words) < 2 {
				return errors.New("that is not a public key: <type> <key> [comment]")
			}
			c, err := o.client()
			if err != nil {
				return err
			}
			find := func() (any, error) {
				answer, err := c.list(cmd.Context(), "/api/v1/ssh-user-keys", nil)
				if err != nil {
					return nil, err
				}
				rows, _ := items(answer)
				rows, _ = selected(rows, []string{"user=" + args[0]})
				i := slices.IndexFunc(rows, func(row any) bool {
					stored := strings.Fields(text(row, "public_key"))
					return len(stored) > 1 && stored[0] == words[0] && stored[1] == words[1]
				})
				if i < 0 {
					return nil, fmt.Errorf("%s has no such key", args[0])
				}
				return rows[i], nil
			}
			found, err := find()
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, "Delete "+args[0]+"'s key "+text(found, "public_key")); err != nil {
				return err
			}
			// Another key may have gone while the question waited.
			if found, err = find(); err != nil {
				return err
			}
			_, err = c.call(cmd.Context(), http.MethodDelete, withQuery("/api/v1/ssh-user-keys/"+text(found, "index"), url.Values{"user": {args[0]}}), nil)
			return err
		},
	}
}

// userDisabled keeps the user's name and role, which the API wants with it.
func (o *options) userDisabled(verb string, disabled bool) *cobra.Command {
	return &cobra.Command{
		Use: verb + " <username>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a console user", Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			answer, err := c.list(cmd.Context(), "/api/iam/users", nil)
			if err != nil {
				return err
			}
			rows, _ := items(answer)
			rows, _ = selected(rows, []string{"username=" + args[0]})
			if len(rows) != 1 {
				return fmt.Errorf("there is no user %s", args[0])
			}
			what := "Enable " + args[0] + ": it can sign in again."
			if disabled {
				what = "Disable " + args[0] + ": its sessions end and it cannot sign in."
			}
			if err := o.confirm(cmd, what); err != nil {
				return err
			}
			_, err = c.call(cmd.Context(), http.MethodPut, "/api/iam/users/"+url.PathEscape(text(rows[0], "id")),
				map[string]any{"displayName": lookup(rows[0], "displayName"), "role": lookup(rows[0], "role"), "disabled": disabled})
			return err
		},
	}
}

// addonConfigure changes some of an add-on's values and, with --version, its version; the API replaces them all.
func (o *options) addonConfigure() *cobra.Command {
	var version, values string
	cmd := &cobra.Command{
		Use: "configure <cluster> <name>", Short: "Change an installed add-on's version or some of its values", Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := o.client()
			if err != nil {
				return err
			}
			address := "/api/v1/clusters/" + url.PathEscape(args[0]) + "/addons/" + url.PathEscape(args[1])
			installed, err := c.call(cmd.Context(), http.MethodGet, address, nil)
			if err != nil {
				return err
			}
			set := map[string]any{}
			if values != "" {
				changed, err := fieldValue("map", values)
				if err != nil {
					return err
				}
				set = changed.(map[string]any)
			}
			was := text(installed, "data.spec.version")
			if err := o.confirm(cmd, fmt.Sprintf("Configure %s of %s: version %s to %s, values %v", args[1], args[0], was, cmp.Or(version, was), values)); err != nil {
				return err
			}
			// Someone else may have configured it while the question waited.
			if installed, err = c.call(cmd.Context(), http.MethodGet, address, nil); err != nil {
				return err
			}
			kept, _ := lookup(installed, "data.spec.values").(map[string]any)
			body := map[string]any{"addonName": text(installed, "data.spec.addonName"), "version": cmp.Or(version, text(installed, "data.spec.version")), "values": merge(kept, set)}
			_, err = c.call(cmd.Context(), http.MethodPut, address, body)
			return err
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "The version to bring it to (default: the one it has)")
	cmd.Flags().StringVar(&values, "values", "", "The values to change (key=value,… or a JSON object); the others stay")
	return cmd
}
