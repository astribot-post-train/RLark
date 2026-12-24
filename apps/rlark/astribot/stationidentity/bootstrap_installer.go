package stationidentity

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// installScript takes the CA, the host of this API as the machine reached it, and the code.
const installScript = `#!/bin/sh
# RLark node bootstrap. Unpacks the installer and runs it once. The machine
# needs curl and tar; the installer brings everything else.
set -eu
[ "$(id -u)" = 0 ] || { echo "run with sudo" >&2; exit 1; }
B=/var/lib/rlark/bootstrap
mkdir -p $B
cat > $B/station-api-ca.crt <<'RLARK_CA'
%[1]sRLARK_CA
want=$(curl -fsS --cacert $B/station-api-ca.crt https://%[2]s/v1/bootstrap/bundle.sha256)
if [ "$(cat $B/bundle.sha256 2>/dev/null)" = "$want" ]; then
  echo "$(date +%%T) the installer of sha256 $want is here already"
else
  echo "$(date +%%T) loading the installer"
  bundle=$B/installer.bundle.tar
  attempt=0
  until curl -fSs -C - --cacert $B/station-api-ca.crt -o $bundle https://%[2]s/v1/bootstrap/bundle; do
    attempt=$((attempt + 1))
    [ $attempt -lt 30 ] || { echo "the installer did not load in 30 attempts" >&2; exit 1; }
    echo "the installer's download broke off; it goes on in 10 s ($attempt/30)" >&2
    sleep 10
  done
  # A part left by an earlier installer makes another file: it goes, and the line is run again.
  echo "$want  $bundle" | sha256sum -c --status - || { rm -f $bundle; echo "the installer loaded is not of sha256 $want: run the line again" >&2; exit 1; }
  rm -f $B/bundle.sha256
  tar -xf $bundle -C $B
  echo "$want" > $B/bundle.sha256
  rm -f $bundle
fi
RLARK_SERVER=https://%[2]s RLARK_CODE=%[3]s RLARK_CA_FILE=$B/station-api-ca.crt exec $B/station-bootstrap
`

// script is what the operator's one command pipes into a shell: it fetches
// the installer over a connection verified with the CA it carries and runs
// it, the same files RLark sends a machine it joins over SSH.
func (b *Bootstrap) script(w http.ResponseWriter, r *http.Request, code string) {
	if !validCode(code) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	_, _ = fmt.Fprintf(w, installScript, b.CA, r.Host, code)
}

// allowBundleRead gives an answer that takes all of the installer, about 2 GB, longer than the server gives API calls.
func (b *Bootstrap) allowBundleRead(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(clock(b.Now).Add(30 * time.Minute))
}

func (b *Bootstrap) bundle(w http.ResponseWriter, r *http.Request) {
	b.allowBundleRead(w)
	w.Header().Set("Content-Type", "application/x-tar")
	http.ServeFile(w, r, b.BundleFile)
}

func (b *Bootstrap) serveBundleDigest(w http.ResponseWriter) {
	// The first answer after the installer changes reads all of it.
	b.allowBundleRead(w)
	digest, err := b.BundleDigest()
	if err != nil {
		unavailable(w, "installer digest", err, "the installer cannot be read")
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, digest+"\n")
}

// BundleDigest is the sha256 of the installer, computed again only when its file changes.
func (b *Bootstrap) BundleDigest() (string, error) {
	b.digestMu.Lock()
	defer b.digestMu.Unlock()
	info, err := os.Stat(b.BundleFile)
	if err != nil {
		return "", err
	}
	stamp := fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
	if stamp == b.bundleStamp {
		return b.bundleDigest, nil
	}
	digest, err := fileDigest(b.BundleFile)
	if err != nil {
		return "", err
	}
	b.bundleDigest, b.bundleStamp = digest, stamp
	return digest, nil
}

// fileDigest is the sha256 of a file in hex.
func fileDigest(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
