package msb

import (
	"testing"

	m "github.com/superradcompany/microsandbox/sdk/go"
)

// The runtime is installed by Version, so it must not fall behind go.mod.
func TestVersionMatchesSDK(t *testing.T) {
	if sdk := m.SDKVersion(); sdk != Version {
		t.Errorf("go.mod has microsandbox %s, but Version is %s: update it and runtimeSHA256", sdk, Version)
	}
}

func TestRuntimeOptions(t *testing.T) {
	for _, c := range []struct{ os, arch, sum string }{
		{"darwin", "arm64", "1956b5435c507b37953a03042d4ef9b82a9874a7016432a893552cd927f8a37f"},
		{"linux", "arm64", "32df073f60645ba4be28b10beac30b47b6ea2d1511d42064efc9a49cdf7ead6d"},
		{"linux", "amd64", "7a7b6914f58bc0806585b128ce99b26088b2572a42be87531ef4424281b42572"},
	} {
		o, err := runtimeOptions(c.os, c.arch)
		if err != nil || o.ExpectedArchiveSHA256 != c.sum || o.Version != Version {
			t.Errorf("%s/%s: %+v, %v", c.os, c.arch, o, err)
		}
	}
	// Without a hash there must be no download at all.
	if o, err := runtimeOptions("darwin", "amd64"); err == nil {
		t.Errorf("an unsupported machine got %+v", o)
	}
}
