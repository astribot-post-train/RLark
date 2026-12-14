package registry

import (
	"context"
	"math"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIndexPlatformsPrefersLinuxAMD64(t *testing.T) {
	entry := func(os, arch, digit string) Descriptor {
		return Descriptor{Digest: "sha256:" + strings.Repeat(digit, 64), Platform: &Platform{OS: os, Architecture: arch}}
	}
	platforms, chosen := indexPlatforms([]Descriptor{entry("linux", "arm64", "1"), entry("linux", "amd64", "2"), entry("windows", "amd64", "3")})
	require.Equal(t, []string{"linux/arm64", "linux/amd64", "windows/amd64"}, platforms)
	require.Equal(t, "sha256:"+strings.Repeat("2", 64), chosen.Digest)
	_, none := indexPlatforms([]Descriptor{entry("unknown", "unknown", "4")})
	require.Nil(t, none)
}

func TestImageSizeRejectsOverflow(t *testing.T) {
	manifest := Manifest{
		Config: Descriptor{Size: 20, Digest: "sha256:" + strings.Repeat("a", 64)},
		Layers: []Descriptor{{Size: math.MaxInt64}},
	}
	_, err := imageInfoFromManifest(t.Context(), func(context.Context, string) (*http.Response, error) {
		t.Fatal("attempted to read the config of an invalid manifest")
		return nil, nil
	}, "example/image", manifest)
	require.ErrorIs(t, err, errRegistryImageUnavailable)
}
