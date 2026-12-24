package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/httpdrain"
	"github.com/rlinf/rlark/apps/rlark/astribot/iam"
	"github.com/rlinf/rlark/apps/rlark/astribot/submission"
	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

type options struct {
	address           string
	dbConfigFile      string
	upstreamTokenFile string
	submissionKeyFile string
	stationKeyFile    string
	stationCanaryUser string
	sessionTTL        time.Duration
	cookieSecure      bool
}

func main() {
	var o options
	flag.StringVar(&o.address, "addr", ":8081", "HTTP listen address")
	flag.StringVar(&o.dbConfigFile, "db-config", "/etc/rlark/db-config.yaml", "PostgreSQL config file")
	flag.StringVar(&o.upstreamTokenFile, "upstream-tokens", "/etc/rlark/iam/upstream-tokens.json", "IAM upstream service-account tokens file")
	flag.StringVar(&o.submissionKeyFile, "submission-signing-key", "", "Optional Ed25519 private key PEM for signing workload submissions")
	flag.StringVar(&o.stationKeyFile, "station-operator-signing-key", "", "Opt-in Ed25519 private key PEM for the dedicated station gateway")
	flag.StringVar(&o.stationCanaryUser, "station-operator-canary-user-id", "", "Limit the enabled station role to this stable IAM user ID")
	flag.DurationVar(&o.sessionTTL, "session-ttl", 168*time.Hour, "IAM session lifetime")
	flag.BoolVar(&o.cookieSecure, "cookie-secure", false, "Set Secure on the IAM session cookie")
	flag.Parse()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, o); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, o options) error {
	if o.sessionTTL <= 0 {
		return errors.New("--session-ttl must be positive")
	}
	var submissionKey ed25519.PrivateKey
	if o.submissionKeyFile != "" {
		var err error
		if submissionKey, err = submission.LoadPrivateKey(o.submissionKeyFile); err != nil {
			return fmt.Errorf("load workload submission signing key: %w", err)
		}
	}
	database, err := db.OpenFromFileConfig(o.dbConfigFile)
	if err != nil {
		return fmt.Errorf("open IAM database: %w", err)
	}
	defer database.Close()
	store := iam.NewPostgresStore(database.DB)
	if err := store.MigrateAndBootstrap(ctx); err != nil {
		return fmt.Errorf("initialize IAM database: %w", err)
	}
	if err := store.DeleteExpiredSessions(ctx, time.Now().UTC()); err != nil {
		return fmt.Errorf("clean expired IAM sessions: %w", err)
	}
	tokens, err := loadUpstreamTokens(o.upstreamTokenFile)
	if err != nil {
		return fmt.Errorf("load IAM upstream tokens: %w", err)
	}
	iamServer := iam.NewServer(store, o.sessionTTL, o.cookieSecure, tokens, submissionKey)
	if err := configureStationOperator(iamServer, o); err != nil {
		return err
	}
	go cleanSessions(ctx, store)
	server := &http.Server{
		Addr: o.address, Handler: iamServer.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("astribot-iam listening on %s", o.address)
	if err := httpdrain.Serve(ctx, server, 10*time.Second, server.ListenAndServe); err != nil {
		return fmt.Errorf("serve IAM: %w", err)
	}
	return nil
}

func configureStationOperator(server *iam.Server, o options) error {
	if o.stationKeyFile == "" && o.stationCanaryUser != "" {
		return errors.New("station operator canary requires the dedicated signing key")
	}
	if o.stationKeyFile != "" {
		key, err := submission.LoadPrivateKey(o.stationKeyFile)
		if err != nil {
			return fmt.Errorf("load station gateway signing key: %w", err)
		}
		if err := server.ConfigureStationOperator(key); err != nil {
			return fmt.Errorf("configure station gateway signing key: %w", err)
		}
	}
	server.RestrictStationOperator(o.stationCanaryUser)
	return nil
}

func cleanSessions(ctx context.Context, store *iam.PostgresStore) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := store.DeleteExpiredSessions(ctx, time.Now().UTC()); err != nil {
				log.Printf("clean expired IAM sessions: %v", err)
			}
		}
	}
}

func loadUpstreamTokens(filename string) (map[iam.Role]string, error) {
	info, err := os.Stat(filename)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat token file: %w", err)
	}
	if info.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("token file permissions must be 0600 or stricter")
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		return nil, fmt.Errorf("read token file: %w", err)
	}
	var values map[string]string
	if err := json.Unmarshal(data, &values); err != nil {
		return nil, fmt.Errorf("decode token file: %w", err)
	}
	return map[iam.Role]string{iam.RoleAdmin: values["admin"], iam.RoleOperator: values["operator"], iam.RoleViewer: values["user"]}, nil
}
