package runner

import (
	"strings"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
)

// RepoToken is the name of the stored GitHub token of one repository. GitHub
// ignores case in names; "@" is in no valid one.
func RepoToken(repo string) string {
	return GitHubToken + "@" + strings.ToLower(strings.ReplaceAll(repo, "/", "@"))
}

// TokenFor returns the GitHub token for tasks in repo: its own, or else the
// general one, or nothing.
func TokenFor(dir config.Dir, repo string) (string, error) {
	if own, err := dir.Secret(RepoToken(repo)); own != "" || err != nil {
		return own, err
	}
	return dir.Secret(GitHubToken)
}

// SharingToken lists the approved repositories that use the general token, if
// there are several: a task in one of them can use it on the others.
func SharingToken(dir config.Dir) ([]string, error) {
	general, err := dir.Secret(GitHubToken)
	if general == "" || err != nil {
		return nil, err
	}
	cfg, err := dir.Load()
	if err != nil {
		return nil, err
	}
	var sharing []string
	for _, repo := range cfg.Repos {
		own, err := dir.Secret(RepoToken(repo))
		if err != nil {
			return nil, err
		}
		if own == "" {
			sharing = append(sharing, repo)
		}
	}
	if len(sharing) < 2 {
		return nil, nil
	}
	return sharing, nil
}
