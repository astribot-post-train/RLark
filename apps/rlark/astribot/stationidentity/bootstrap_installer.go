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

// script is what the operator's one command pipes into a shell: it fetches
// the installer over a connection verified with the CA it carries and runs
// it, the same files RLark sends a machine it joins over SSH.
func (b *Bootstrap) script(w http.ResponseWriter, r *http.Request, code string) {
	if !validCode(code) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	_ = scripts.ExecuteTemplate(w, "install.sh.tmpl", struct{ CA, StationAPI, Code string }{string(b.CA), r.Host, code})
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
