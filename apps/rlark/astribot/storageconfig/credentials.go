package storageconfig

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/rlinf/rlark/apps/rlark/astribot/storageref"
	"github.com/rlinf/rlark/apps/rlark/pkg/gateway/storage"
)

const SMBPort = "445"

var errSMBUnreachable = errors.New("connect smb server")

// ValidateClassCredentials checks that the Gateway reaches the storage and, for S3, that the access key opens the bucket.
func ValidateClassCredentials(ctx context.Context, stored StoredClass) error {
	switch stored.Type {
	case storageref.TypeSMB:
		return validateSMBReachable(ctx, stored.Host, SMBPort)
	case storageref.TypeHostPath:
		// The directory lives on the nodes; a Pod that cannot mount it reports
		// FailedMount on its node.
		return nil
	}
	config := storage.DefaultConfig()
	config.Provider = stored.Provider
	config.Endpoint = stored.Endpoint
	config.AccessKeyId = stored.AccessKeyID
	config.SecretAccessKey = stored.AccessKey
	config.Region = stored.Region
	config.UsePathStyle = stored.PathStyle
	config.Bucket = stored.Bucket
	client, err := storage.NewClient(config)
	if err != nil {
		return fmt.Errorf("create storage client: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := client.ValidateBucketCredentials(ctx); err != nil {
		return fmt.Errorf("head storage bucket: %w", err)
	}
	return nil
}

func CredentialErrorMessage(err error, port string) string {
	if errors.Is(err, errSMBUnreachable) {
		return "smb server is not reachable on port " + port
	}
	return "storage credentials cannot access the configured bucket"
}

// validateSMBReachable only proves the SMB port accepts connections; the
// gateway has no SMB client, so credentials are checked when the CSI driver
// mounts the share.
func validateSMBReachable(ctx context.Context, host, port string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return fmt.Errorf("%w: %w", errSMBUnreachable, err)
	}
	return conn.Close()
}
