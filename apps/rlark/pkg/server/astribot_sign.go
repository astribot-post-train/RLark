package server

import (
	"context"
	"crypto/x509"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	gocache "github.com/patrickmn/go-cache"

	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

// certificateRevocationStore is what the server needs of the revocation store (db.RevokedCertificateStore), so
// that tests can stand in for the database.
type certificateRevocationStore interface {
	AddRevokedCertificate(context.Context, *db.RevokedCertificateModel) error
	IsCertificateRevoked(context.Context, string, string, string) (bool, error)
}

// admitClientCertificate lets a request in on its client certificate until release: within the telemetry limits, not
// revoked, and refused while revocations cannot be read. A request that is not admitted has been answered.
func (s *Server) admitClientCertificate(ctx *gin.Context, client *x509.Certificate, meta map[string]string) (release func(), admitted bool) {
	leaveTelemetry, withinLimits := s.admitNetworkTelemetry(ctx, meta)
	if !withinLimits {
		return nil, false
	}
	defer func() {
		if !admitted {
			leaveTelemetry()
		}
	}()
	revoked, err := s.checkCertRevoked(ctx, "x509", client.SerialNumber.String(), fmt.Sprintf("%x", client.SubjectKeyId))
	if err != nil {
		ctx.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "certificate revocation check unavailable"})
		return nil, false
	}
	if revoked {
		ctx.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "client certificate revoked"})
		return nil, false
	}
	return leaveTelemetry, true
}

// checkCertRevoked caches only revocations: caching an allow decision delays revocation and masks an unavailable
// store until the cache entry expires.
func (s *Server) checkCertRevoked(ctx context.Context, certType, serialNumber, subjectKeyID string) (bool, error) {
	cacheKey := fmt.Sprintf("%s:%s:%s", certType, serialNumber, subjectKeyID)
	if _, revoked := s.rcCache.Get(cacheKey); revoked {
		return true, nil
	}
	if s.rcStore == nil {
		return false, nil
	}
	revoked, err := s.rcStore.IsCertificateRevoked(ctx, certType, serialNumber, subjectKeyID)
	if err != nil {
		return false, fmt.Errorf("check certificate revocation: %w", err)
	}
	if revoked {
		s.rcCache.Set(cacheKey, true, gocache.DefaultExpiration)
	}
	return revoked, nil
}

// invalidRevocation says what is wrong with a revocation's certificate identity, or nothing. A revocation is stored
// as the identity the certificate check looks up (decimal serial, lowercase hex subject key ID for x509), so one
// written any other way would never match the certificate it names.
func invalidRevocation(req RevokeCertRequest) string {
	named := req.SerialNumber != "" && req.SubjectKeyID != ""
	padded := strings.TrimSpace(req.SubjectKeyID) != req.SubjectKeyID
	tooLong := len(req.SubjectKeyID) > 512 || len(req.Reason) > 1024
	if !named || padded || tooLong {
		return "invalid certificate identity"
	}
	switch req.CertType {
	case "ssh":
		serial, err := strconv.ParseUint(req.SerialNumber, 10, 64)
		canonicalSerial := err == nil && strconv.FormatUint(serial, 10) == req.SerialNumber
		if !canonicalSerial {
			return "invalid certificate serial"
		}
	case "x509":
		serial, isNumber := new(big.Int).SetString(req.SerialNumber, 10)
		canonicalSerial := isNumber && serial.String() == req.SerialNumber
		if !canonicalSerial || serial.Sign() <= 0 || serial.BitLen() > 160 {
			return "invalid certificate serial"
		}
		keyID, err := hex.DecodeString(req.SubjectKeyID)
		canonicalKeyID := err == nil && hex.EncodeToString(keyID) == req.SubjectKeyID
		if !canonicalKeyID {
			return "invalid certificate subject key ID"
		}
	default:
		return "invalid certificate identity"
	}
	return ""
}
