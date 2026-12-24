package rlarkctl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

const (
	sshKeys      = "/api/v1/ssh-user-keys"
	consoleUsers = "/api/iam/users"
)

type sshKey struct {
	Index     int    `json:"index"`
	User      string `json:"user"`
	PublicKey string `json:"public_key"`
}

type consoleUser struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"displayName"`
	Role        string `json:"role"`
}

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
			return o.deleteSSHKey(cmd, args[0], words)
		},
	}
}

// deleteSSHKey deletes a key by what it is: the API deletes by a position, which moves when another key goes.
func (o *options) deleteSSHKey(cmd *cobra.Command, user string, words []string) error {
	c, err := o.client()
	if err != nil {
		return err
	}
	found, err := c.sshKey(cmd.Context(), user, words)
	if err != nil {
		return err
	}
	if err := o.confirm(cmd, "Delete "+user+"'s key "+found.PublicKey); err != nil {
		return err
	}
	// Another key may have gone while the question waited.
	if found, err = c.sshKey(cmd.Context(), user, words); err != nil {
		return err
	}
	address := withQuery(sshKeys+"/"+strconv.Itoa(found.Index), url.Values{"user": {user}})
	_, err = c.call(cmd.Context(), http.MethodDelete, address, nil)
	return err
}

// sshKey is the user's stored key of the same type and content, whatever its comment.
func (c *client) sshKey(ctx context.Context, user string, words []string) (sshKey, error) {
	keys, err := readList[sshKey](ctx, c, sshKeys, nil, items)
	if err != nil {
		return sshKey{}, err
	}
	for _, key := range keys {
		stored := strings.Fields(key.PublicKey)
		if key.User == user && len(stored) > 1 && slices.Equal(stored[:2], words[:2]) {
			return key, nil
		}
	}
	return sshKey{}, fmt.Errorf("%s has no such key", user)
}

func (o *options) userDisabled(verb string, disabled bool) *cobra.Command {
	return &cobra.Command{
		Use: verb + " <username>", Short: strings.ToUpper(verb[:1]) + verb[1:] + " a console user", Args: cobra.ExactArgs(1),
		RunE: o.api(func(cmd *cobra.Command, c *client, args []string) error {
			return o.setDisabled(cmd, c, args[0], disabled)
		}),
	}
}

// setDisabled keeps the user's name and role, which the API wants with it.
func (o *options) setDisabled(cmd *cobra.Command, c *client, username string, disabled bool) error {
	users, err := readList[consoleUser](cmd.Context(), c, consoleUsers, nil, rowsAt("users"))
	if err != nil {
		return err
	}
	at := slices.IndexFunc(users, func(user consoleUser) bool { return user.Username == username })
	if at < 0 {
		return fmt.Errorf("there is no user %s", username)
	}
	user := users[at]
	what := "Enable " + username + ": it can sign in again."
	if disabled {
		what = "Disable " + username + ": its sessions end and it cannot sign in."
	}
	if err := o.confirm(cmd, what); err != nil {
		return err
	}
	_, err = c.call(cmd.Context(), http.MethodPut, consoleUsers+"/"+url.PathEscape(user.ID),
		object{"displayName": user.DisplayName, "role": user.Role, "disabled": disabled})
	return err
}
