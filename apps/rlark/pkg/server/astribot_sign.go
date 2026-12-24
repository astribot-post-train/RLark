package server

import (
	"context"
	"encoding/hex"
	"math/big"
	"strconv"
	"strings"

	"github.com/rlinf/rlark/apps/rlark/pkg/db"
)

// certificateRevocationStore is what the server needs of the revocation store (db.RevokedCertificateStore), so
// that tests can stand in for the database.
type certificateRevocationStore interface {
	AddRevokedCertificate(context.Context, *db.RevokedCertificateModel) error
	IsCertificateRevoked(context.Context, string, string, string) (bool, error)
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
