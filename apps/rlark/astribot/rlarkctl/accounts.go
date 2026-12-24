package rlarkctl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
)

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
			found, err := c.sshKey(cmd.Context(), args[0], words)
			if err != nil {
				return err
			}
			if err := o.confirm(cmd, "Delete "+args[0]+"'s key "+text(found, "public_key")); err != nil {
				return err
			}
			// Another key may have gone while the question waited.
			if found, err = c.sshKey(cmd.Context(), args[0], words); err != nil {
				return err
			}
			_, err = c.call(cmd.Context(), http.MethodDelete, withQuery("/api/v1/ssh-user-keys/"+text(found, "index"), url.Values{"user": {args[0]}}), nil)
			return err
		},
	}
}

// sshKey is the user's stored key of the same type and content, whatever its comment.
func (c *client) sshKey(ctx context.Context, user string, words []string) (any, error) {
	answer, err := c.list(ctx, "/api/v1/ssh-user-keys", nil)
	if err != nil {
		return nil, err
	}
	rows, _ := items(answer)
	for _, row := range where(rows, map[string]string{"user": user}) {
		stored := strings.Fields(text(row, "public_key"))
		if len(stored) > 1 && stored[0] == words[0] && stored[1] == words[1] {
			return row, nil
		}
	}
	return nil, fmt.Errorf("%s has no such key", user)
}

// userDisabled keeps the user's name and role, which the API wants with it.
func (o *options) userDisabled(verb string, disabled bool) *cobra.Command {
	return &cobra.Command{
		Use: verb + " <username>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a console user", Args: cobra.ExactArgs(1),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			answer, err := c.list(cmd.Context(), "/api/iam/users", nil)
			if err != nil {
				return err
			}
			rows, _ := items(answer)
			rows = where(rows, map[string]string{"username": args[0]})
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
		}),
	}
}
