package rlarkctl

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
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
	answer, err := c.call(ctx, http.MethodPost, "/api/iam/login", map[string]string{"username": user, "password": password})
	if err != nil {
		return config{}, err
	}
	session, err := typed[struct{ Token, Role, ExpiresAt string }](answer)
	if err != nil || session.Token == "" {
		return config{}, fmt.Errorf("%s did not answer with a session: is it the console's address?", address)
	}
	return config{URL: address, Token: session.Token, User: user, Role: session.Role, ExpiresAt: session.ExpiresAt}, nil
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
			open := signInAtTerminal
			if t.tokenFile != "" {
				open = signInWithToken
			}
			session, err := open(cmd, t)
			if err != nil {
				return err
			}
			if err := session.save(); err != nil {
				return err
			}
			said := session.URL + " " + session.User + " " + session.Role + " " + session.ExpiresAt
			fmt.Fprintln(cmd.OutOrStdout(), "signed in to", strings.TrimSpace(said))
			return nil
		},
	}
	t.flags(cmd.Flags())
	return cmd
}

func logoutCommand() *cobra.Command {
	return &cobra.Command{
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
			_, ended := c.call(cmd.Context(), http.MethodPost, "/api/iam/logout", nil)
			if err := (config{URL: stored.URL}).save(); err != nil {
				return err
			}
			var refused *apiError
			if errors.As(ended, &refused) && (refused.status == http.StatusNotFound || refused.status == http.StatusUnauthorized) {
				return nil
			}
			return ended
		},
	}
}

// signInWithToken keeps the token of --token-file once a request with it is answered.
func signInWithToken(cmd *cobra.Command, t *target) (config, error) {
	c, err := t.client()
	if err != nil {
		return config{}, err
	}
	if _, err := c.call(cmd.Context(), http.MethodGet, clusters, nil); err != nil {
		return config{}, err
	}
	return config{URL: c.base.String(), Token: c.token}, nil
}

func signInAtTerminal(cmd *cobra.Command, t *target) (config, error) {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return config{}, errors.New("the user and the password are typed at a terminal; a program uses --token-file")
	}
	stored, err := loadConfig()
	if err != nil {
		return config{}, err
	}
	fmt.Fprint(cmd.ErrOrStderr(), "user: ")
	user, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return config{}, err
	}
	password, err := askSecret(cmd, "password")
	if err != nil {
		return config{}, err
	}
	return signIn(cmd.Context(), t.address(stored), strings.TrimSpace(user), password)
}
