package msb

import (
	"fmt"

	m "github.com/superradcompany/microsandbox/sdk/go"
)

// runtimeSHA256 holds the hash of each microsandbox archive for Version. The
// runtime is the one download that runs on the host itself, so it must be the
// file this release was tested with. Change these together with Version.
var runtimeSHA256 = map[string]string{
	"darwin/arm64": "1956b5435c507b37953a03042d4ef9b82a9874a7016432a893552cd927f8a37f",
	"linux/arm64":  "32df073f60645ba4be28b10beac30b47b6ea2d1511d42064efc9a49cdf7ead6d",
	"linux/amd64":  "7a7b6914f58bc0806585b128ce99b26088b2572a42be87531ef4424281b42572",
}

// runtimeOptions says which runtime to install on this kind of machine. It
// never returns options that would install one unchecked.
func runtimeOptions(goos, goarch string) (m.InstallOptions, error) {
	sum := runtimeSHA256[goos+"/"+goarch]
	if sum == "" {
		return m.InstallOptions{}, fmt.Errorf("microVMs are not supported on %s/%s", goos, goarch)
	}
	return m.InstallOptions{Version: Version, ExpectedArchiveSHA256: sum}, nil
}
