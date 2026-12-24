package stationapi

import (
	_ "embed"
	"fmt"
	"io"
	"net/http"
	"os"
	"text/template"
	"time"

	"github.com/rlinf/rlark/astribot/station/network/tunneldoc/digest"
)

//go:embed scripts/install.sh.tmpl
var installScriptText string

var installScript = template.Must(template.New("install").Parse(installScriptText))

// script is what the operator's one command pipes into a shell: it fetches the installer over a connection verified with
// the CA it carries and runs it.
func (b *Bootstrap) script(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	if !codePattern.MatchString(code) {
		writeError(w, r, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	_ = installScript.Execute(w, struct{ CA, StationAPI, Code string }{string(b.CA), r.Host, code})
}

// serveCA is public: an operator's command fetches the CA without verifying the connection, compares it with the
// digest the command holds, and verifies every connection after that with it. The CA outlives the certificates it
// signs, so a command stays good when this API's certificate is renewed.
func (b *Bootstrap) serveCA(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/x-pem-file")
	_, _ = w.Write(b.CA)
}

// allowBundleRead gives an answer that takes all of the installer, about 2 GB, longer than the server gives API calls.
func (b *Bootstrap) allowBundleRead(w http.ResponseWriter) {
	_ = http.NewResponseController(w).SetWriteDeadline(b.Now().Add(30 * time.Minute))
}

func (b *Bootstrap) bundle(w http.ResponseWriter, r *http.Request) {
	b.allowBundleRead(w)
	w.Header().Set("Content-Type", "application/x-tar")
	http.ServeFile(w, r, b.BundleFile)
}

func (b *Bootstrap) serveBundleDigest(w http.ResponseWriter, r *http.Request) {
	// The first answer after the installer changes reads all of it.
	b.allowBundleRead(w)
	bundleDigest, err := b.BundleDigest()
	if err != nil {
		unavailable(w, r, "installer digest", err, "the installer cannot be read")
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	_, _ = io.WriteString(w, bundleDigest+"\n")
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
	bundleDigest, err := digest.File(b.BundleFile)
	if err != nil {
		return "", err
	}
	b.bundleDigest, b.bundleStamp = bundleDigest, stamp
	return bundleDigest, nil
}
