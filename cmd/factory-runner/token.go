package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/internal/runner"
)

// saveToken asks for a GitHub token, for one repository or, with an empty repo,
// for all that have none of their own.
func saveToken(dir config.Dir, repo string, out io.Writer) error {
	const prompt = "Paste a fine-grained GitHub token limited to %s (Contents and Pull requests: read and write)"
	if repo == "" {
		if err := saveSecret(dir, runner.GitHubToken, fmt.Sprintf(prompt, "the repo")); err != nil {
			return err
		}
		return warnShared(dir, out)
	}
	cfg, err := dir.Load()
	if err != nil {
		return err
	}
	if !cfg.RepoApproved(repo) {
		return fmt.Errorf("%s is not approved: run factory runner repo add %s first", repo, repo)
	}
	return saveSecret(dir, runner.RepoToken(repo), fmt.Sprintf(prompt, repo))
}

// warnShared says so if one token serves several repositories.
func warnShared(dir config.Dir, out io.Writer) error {
	repos, err := runner.SharingToken(dir)
	if err != nil || len(repos) == 0 {
		return err
	}
	fmt.Fprintf(out, "Note: %s share one GitHub token, so a task in one of them can also reach the others, as far as "+
		"the token does. To give a repository its own: factory runner github-token -repo <owner/name>\n", strings.Join(repos, ", "))
	return nil
}

// addRepo approves a repository.
func addRepo(dir config.Dir, repo string, out io.Writer) error {
	if _, err := dir.ApproveRepo(repo); err != nil {
		return err
	}
	return warnShared(dir, out)
}

// removeRepo takes an approval back and deletes the repository's own token.
func removeRepo(dir config.Dir, repo string) error {
	if err := dir.RemoveRepo(repo); err != nil {
		return err
	}
	// The name is typed by a person and need not be a repository's.
	name := runner.RepoToken(repo)
	if strings.ContainsAny(name, `/\`) {
		return nil
	}
	if err := os.Remove(dir.Path("secrets", name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("the approval is gone, but its GitHub token is still in %s: %w", dir.Path("secrets"), err)
	}
	return nil
}
