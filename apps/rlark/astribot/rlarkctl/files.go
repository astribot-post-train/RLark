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
	"path"
	"path/filepath"

	"github.com/spf13/cobra"
)

func storagePath(class string) string { return "/api/v1/storage/storageclass/" + url.PathEscape(class) }

func (o *options) storageUpload() *cobra.Command {
	var prefix string
	cmd := &cobra.Command{
		Use: "upload <class> <file>...", Args: cobra.MinimumNArgs(2),
		Short: "Put files into a storage under --prefix (the console takes 500 MB a file)",
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			return o.uploadFiles(cmd, c, args[0], prefix, args[1:])
		}),
	}
	cmd.Flags().StringVar(&prefix, "prefix", "", "What goes before the files' names, such as models/")
	return cmd
}

func (o *options) uploadFiles(cmd *cobra.Command, c *client, class, prefix string, names []string) error {
	var files []picked
	keys := map[string]string{}
	for _, name := range names {
		key := prefix + filepath.Base(name)
		if other, taken := keys[key]; taken {
			return fmt.Errorf("%s and %s would both be %s", other, name, key)
		}
		keys[key] = name
		files = append(files, picked{name: name, shown: name + " as " + key})
	}
	question := "Put into the storage " + class + ":" + shown(files) + "\nA file there of the same key is replaced."
	if err := o.confirm(cmd, question); err != nil {
		return err
	}
	return inTurn(files, func(file picked) error {
		return c.uploadFile(cmd, class, file.name, prefix+filepath.Base(file.name))
	})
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

func (o *options) storageDownload() *cobra.Command {
	return &cobra.Command{
		Use: "download <class> <key> [file]", Short: "Get a file out of a storage", Args: cobra.RangeArgs(2, 3),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			out := path.Base(args[1])
			if len(args) == 3 {
				out = args[2]
			}
			return c.downloadFile(cmd, args[0], args[1], out)
		}),
	}
}

// downloadFile gets a file by the signed address the Gateway gives for it, to which no token is sent.
func (c *client) downloadFile(cmd *cobra.Command, class, key, out string) error {
	address := storagePath(class) + "/object/" + escapeSegments(key) + "?expire=3600"
	signed, err := read[struct{ URL string }](cmd.Context(), c, address)
	if err != nil {
		return err
	}
	if out == "" || out == "-" {
		return copySigned(cmd.Context(), signed.URL, cmd.OutOrStdout())
	}
	file, err := newFile(out)
	if err != nil {
		return err
	}
	return writeWhole(cmd.Context(), file, func(ctx context.Context) error { return copySigned(ctx, signed.URL, file) })
}

// copySigned writes the file at a signed address. An error of the request names the address, whose signature lets
// anyone get the file: it is told without it.
func copySigned(ctx context.Context, address string, to io.Writer) error {
	response, err := getSigned(ctx, address)
	var named *url.Error
	if errors.As(err, &named) {
		return fmt.Errorf("get the file from the storage: %w", named.Err)
	}
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("the storage answered %s", response.Status)
	}
	_, err = io.Copy(to, response.Body)
	return err
}

func getSigned(ctx context.Context, address string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	return http.DefaultClient.Do(request)
}
