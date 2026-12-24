package rlarkctl

import (
	"context"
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
	"syscall"

	"github.com/spf13/cobra"
)

func storagePath(class string) string { return "/api/v1/storage/storageclass/" + url.PathEscape(class) }

func (o *options) storageUpload() *cobra.Command {
	var prefix string
	cmd := &cobra.Command{
		Use: "upload <class> <file>...", Short: "Put files into a storage under --prefix (the console takes 500 MB a file)", Args: cobra.MinimumNArgs(2),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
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
				return c.uploadFile(cmd, args[0], target.name, prefix+filepath.Base(target.name))
			})
		}),
	}
	cmd.Flags().StringVar(&prefix, "prefix", "", "What goes before the files' names, such as models/")
	return cmd
}

func (c *client) uploadFile(cmd *cobra.Command, class, name, key string) error {
	file, err := os.Open(name)
	if err != nil {
		return err
	}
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
	response, err := c.send(cmd.Context(), http.MethodPost, storagePath(class)+"/upload", form.FormDataContentType(), body)
	_ = body.Close()
	_ = file.Close()
	if err != nil {
		return err
	}
	_ = response.Body.Close()
	fmt.Fprintln(cmd.OutOrStdout(), "uploaded", key)
	return nil
}

// storageDownload gets a file by the signed address the Gateway gives for it, to which no token is sent. What came of a
// file whose download broke off or was interrupted is removed.
func (o *options) storageDownload() *cobra.Command {
	return &cobra.Command{
		Use: "download <class> <key> [file]", Short: "Get a file out of a storage", Args: cobra.RangeArgs(2, 3),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			address := storagePath(args[0]) + fillPath("/object/{key...}?expire=3600", func(string) string { return args[1] })
			signed, err := read[struct{ URL string }](cmd.Context(), c, address)
			if err != nil {
				return err
			}
			out := path.Base(args[1])
			if len(args) == 3 {
				out = args[2]
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			answered := false
			err = writeOut(cmd, out, false, func() (io.ReadCloser, error) {
				response, err := getSigned(ctx, signed.URL)
				if err != nil {
					return nil, err
				}
				answered = true
				if response.StatusCode != http.StatusOK {
					_ = response.Body.Close()
					return nil, fmt.Errorf("the storage answered %s", response.Status)
				}
				return response.Body, nil
			})
			// With no answer, out may be a file that was there before.
			if err != nil && answered && out != "-" {
				_ = os.Remove(out)
			}
			return err
		}),
	}
}

// getSigned gets a signed address. The errors name the address, whose signature lets anyone get the file: they are told
// without it.
func getSigned(ctx context.Context, address string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	var response *http.Response
	if err == nil {
		response, err = http.DefaultClient.Do(request)
	}
	var named *url.Error
	if errors.As(err, &named) {
		return nil, fmt.Errorf("get the file from the storage: %w", named.Err)
	}
	return response, err
}
