package rlarkctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// signIn opens a session at the console, as its sign-in page does.
func signIn(ctx context.Context, address, user, password string) (config, error) {
	c, err := newClient(address, "")
	if err != nil {
		return config{}, err
	}
	answer, err := c.call(ctx, "POST", "/api/iam/login", map[string]string{"username": user, "password": password})
	if err != nil {
		return config{}, err
	}
	session := config{URL: address, Token: text(answer, "token"), User: user, Role: text(answer, "role"), ExpiresAt: text(answer, "expiresAt")}
	if session.Token == "" {
		return config{}, fmt.Errorf("%s did not answer with a session: is it the console's address?", address)
	}
	return session, nil
}

func loginCommand(t *target) *cobra.Command {
	cmd := &cobra.Command{
		Use: "login", Short: "Sign in to the console (user and password, at the terminal) or keep a service account's token",
		Long: `Sign in to the console at --url with a user and a password, both typed at the terminal, and keep the session's
token; or, with --token-file, keep a service account's token, which the Gateway (not the console) takes. Both are kept
with the address in the config file, readable by its owner only: RLARKCTL_CONFIG, or rlarkctl/config.json in the
user's configuration directory.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stored, err := loadConfig()
			if err != nil {
				return err
			}
			address := strings.TrimRight(firstOf(t.url, os.Getenv("RLARKCTL_URL"), stored.URL), "/")
			var session config
			if t.tokenFile != "" {
				data, err := os.ReadFile(t.tokenFile)
				if err != nil {
					return err
				}
				session = config{URL: address, Token: strings.TrimSpace(string(data))}
				c, err := newClient(address, session.Token)
				if err != nil {
					return err
				}
				if _, err := c.call(cmd.Context(), "GET", "/api/v1/clusters", nil); err != nil {
					return err
				}
			} else {
				if !term.IsTerminal(int(os.Stdin.Fd())) {
					return errors.New("the user and the password are typed at a terminal; a program uses --token-file")
				}
				fmt.Fprint(cmd.ErrOrStderr(), "user: ")
				user, err := bufio.NewReader(os.Stdin).ReadString('\n')
				if err != nil {
					return err
				}
				password, err := askSecret(cmd, "password", "")
				if err != nil {
					return err
				}
				if session, err = signIn(cmd.Context(), address, strings.TrimSpace(user), password); err != nil {
					return err
				}
			}
			if err := session.save(); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "signed in to", strings.TrimSpace(session.URL+" "+session.User+" "+session.Role+" "+session.ExpiresAt))
			return nil
		},
	}
	t.flags(cmd.Flags())
	return cmd
}

func logoutCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use: "logout", Short: "End the session and forget its token", Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			stored, err := loadConfig()
			if err != nil {
				return err
			}
			// The token is forgotten even when the console cannot be told. A service account's token has no session:
			// the Gateway answers 404.
			c, err := newClient(stored.URL, stored.Token)
			if err != nil {
				return err
			}
			_, ended := c.call(cmd.Context(), "POST", "/api/iam/logout", nil)
			if err := (config{URL: stored.URL}).save(); err != nil {
				return err
			}
			var refused *apiError
			if errors.As(ended, &refused) && (refused.status == 404 || refused.status == 401) {
				return nil
			}
			return ended
		},
	}
	return cmd
}
