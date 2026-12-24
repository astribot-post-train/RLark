package release

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/rlinf/rlark/apps/rlark/astribot/release/controlplane"
)

const newInstaller = "registry.rlark.internal:5443/rlark/staging-artifact@sha256:bbbbbbbbbbbb00000000000000000000000000000000000000000000000000b1"

// The environment's installer is laid down before Station API is started on it, and Station API serves it before the
// stage is done; a site that has it writes nothing, and is still asked what it serves.
func TestApplyLaysDownTheEnvironmentsInstaller(t *testing.T) {
	s := newFakeSite(t)
	_, environment, release := writeFiles(t)
	release.Images["installer-"+environment.Name] = newInstaller
	desired := environment.Desired(release, testClusters)
	desired.Compose = environment.Compose(Tree{Compose: s.compose.File}, release)
	var out bytes.Buffer
	run := newRun(t, s, environment, desired, &out)
	if err := run.Apply(context.Background()); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !slices.Equal(s.put, []string{newInstaller}) || s.compose.Variables[controlplane.InstallerVariable] != newInstaller ||
		!strings.Contains(out.String(), "station-api: installer "+short(newInstaller)+", SHA-256 "+installerSum(newInstaller)) {
		t.Fatalf("laid down %v, the values %v\n%s", s.put, s.compose.Variables, out.String())
	}
	out.Reset()
	if err := newRun(t, s, environment, desired, &out).Apply(context.Background()); err != nil || !slices.Equal(s.put, []string{newInstaller, newInstaller}) {
		t.Fatalf("a second run: %v, laid down %v\n%s", err, s.put, out.String())
	}

	// A Station API that serves another installer than the one laid down does not settle.
	release.Images["installer-"+environment.Name] = strings.Replace(newInstaller, "b1", "b2", 1)
	desired.Compose = environment.Compose(Tree{Compose: s.compose.File}, release)
	// Nor does it in the run after, which finds the service itself as stated.
	for range 2 {
		stale := newRun(t, s, environment, desired, &out)
		stale.Site.Station = staleStation{s}
		var stopped *StageError
		if err := stale.Apply(context.Background()); !errors.As(err, &stopped) || stopped.Stage != "station-api" || !strings.Contains(stopped.Reading, "serves an installer of SHA-256") {
			t.Fatalf("a stale installer: %v", err)
		}
	}
}

// The site's registry holds the release's images and the base the installer is built over, not the installer.
func TestSiteImagesAreWithoutTheInstaller(t *testing.T) {
	_, environment, release := writeFiles(t)
	environment.Installer.Base = strings.Replace(newInstaller, "b1", "b0", 1)
	without := environment.SiteImages(release)
	release.Images["installer-"+environment.Name] = newInstaller
	if images := environment.SiteImages(release); !slices.Equal(images, without) || !slices.Contains(images, environment.Installer.Base) || !slices.Contains(images, newRobot) {
		t.Errorf("the site's images: %v", images)
	}
	if release.Images["installer-"+environment.Name] != newInstaller {
		t.Error("the release lost its installer")
	}
}

// staleStation serves the installer the site had.
type staleStation struct{ *fakeSite }

func (staleStation) Served(context.Context) (string, error) { return installerSum(newInstaller), nil }
