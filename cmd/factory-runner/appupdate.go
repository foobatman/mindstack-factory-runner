// Updates of the Mac app: finding the newest installer and fetching it.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
)

const (
	// Of a public repository that has the files of every part. The runner's are the latest
	// release there, and its tags begin with tagPrefix.
	releases  = "https://github.com/foobatman/homebrew-factory/releases"
	tagPrefix = "runner-"
	pkgName   = "factory-runner-darwin-arm64.pkg"
	pkgMax    = 500 << 20
)

// appUpdate is what "app update" prints.
type appUpdate struct {
	Newest string `json:"newest"`
	Newer  bool   `json:"newer"`          // than this program
	Path   string `json:"path,omitempty"` // of the installer, for the app to open
}

// updateApp says which release is the newest and, unless it is only to check, fetches
// its installer. The person installs it: macOS asks for their password.
func updateApp(ctx context.Context, dir config.Dir, check bool) (appUpdate, error) {
	latest, err := latestRelease(ctx, releases)
	if err != nil {
		return appUpdate{}, err
	}
	u := appUpdate{Newest: latest, Newer: newer(version, latest)}
	if !check {
		u.Path, err = fetchPackage(ctx, dir, releases, latest)
	}
	return u, err
}

var (
	releaseRe = regexp.MustCompile(`\Av[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}\z`)
	numbersRe = regexp.MustCompile(`\Av([0-9]{1,6})\.([0-9]{1,6})\.([0-9]{1,6})(-|\z)`)
)

// newer says whether latest is above have. A build without a number is never told to
// update.
func newer(have, latest string) bool {
	a, b := numbersRe.FindStringSubmatch(have), numbersRe.FindStringSubmatch(latest)
	if a == nil || b == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			return y > x
		}
	}
	return false
}

// latestRelease reads the newest version from where GitHub sends "latest".
func latestRelease(ctx context.Context, base string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, base+"/latest", nil)
	if err != nil {
		return "", err
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	res.Body.Close()
	latest, ok := strings.CutPrefix(path.Base(res.Header.Get("Location")), tagPrefix)
	if !ok || !releaseRe.MatchString(latest) {
		return "", errors.New("the newest version could not be found")
	}
	return latest, nil
}

// fetchPackage downloads the installer of a release and checks it against the
// release's checksums. It keeps one installer at a time.
func fetchPackage(ctx context.Context, dir config.Dir, base, version string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	folder := dir.Path("update")
	if err := os.RemoveAll(folder); err != nil {
		return "", err
	}
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return "", err
	}
	from := base + "/download/" + tagPrefix + version + "/"
	var sums strings.Builder
	if err := download(ctx, from+"SHA256SUMS", &sums, 1<<20); err != nil {
		return "", err
	}
	part := filepath.Join(folder, "part")
	defer os.Remove(part)
	f, err := os.OpenFile(part, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	if err := errors.Join(download(ctx, from+pkgName, io.MultiWriter(f, sum), pkgMax), f.Close()); err != nil {
		return "", err
	}
	if !strings.Contains("\n"+sums.String(), "\n"+hex.EncodeToString(sum.Sum(nil))+"  "+pkgName+"\n") {
		return "", errors.New("the download is damaged: its checksum is wrong. Try again")
	}
	done := filepath.Join(folder, "factory-runner-"+version+".pkg")
	return done, os.Rename(part, done)
}

func download(ctx context.Context, address string, to io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s could not be downloaded: %s", path.Base(address), res.Status)
	}
	n, err := io.Copy(to, io.LimitReader(res.Body, limit+1))
	if err == nil && n > limit {
		err = fmt.Errorf("%s is too large", path.Base(address))
	}
	return err
}
