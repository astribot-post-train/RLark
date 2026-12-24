package server

import (
	"strings"
	"testing"
)

func TestInvalidRevocation(t *testing.T) {
	for _, test := range []struct{ certType, serial, subject, want string }{
		{"x509", "12", "0a1b", ""},
		{"ssh", "0", "any", ""},
		{"pgp", "12", "0a1b", "invalid certificate identity"},
		{"x509", "", "0a1b", "invalid certificate identity"},
		{"ssh", "12", " any", "invalid certificate identity"},
		{"ssh", "12", strings.Repeat("a", 513), "invalid certificate identity"},
		{"ssh", "012", "any", "invalid certificate serial"},
		{"x509", "0", "0a1b", "invalid certificate serial"},
		{"x509", "0x0c", "0a1b", "invalid certificate serial"},
		{"x509", "12", "0A1B", "invalid certificate subject key ID"},
	} {
		if got := invalidRevocation(RevokeCertRequest{CertType: test.certType, SerialNumber: test.serial, SubjectKeyID: test.subject}); got != test.want {
			t.Errorf("%+v: got %q", test, got)
		}
	}
}
