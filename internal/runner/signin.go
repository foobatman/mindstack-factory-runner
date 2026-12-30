package runner

import (
	"errors"
	"io/fs"
	"os"

	"github.com/foobatman/mindstack-factory-runner/internal/claude"
	"github.com/foobatman/mindstack-factory-runner/internal/config"
)

// signInRefused is an empty file. Claude refused the saved sign-in at the time it was
// written, so it says nothing about a sign-in that was saved later.
const signInRefused = "signin-refused"

// SignInRefused reports whether Claude refused the sign-in that is saved, for example
// because it has expired.
func SignInRefused(dir config.Dir) (bool, error) {
	refused, err := os.Stat(dir.Path(signInRefused))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	saved, err := os.Stat(dir.Path("secrets", ClaudeToken))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	return refused.ModTime().After(saved.ModTime()), nil
}

// noteSignIn remembers what a turn showed about the sign-in it used, unless another
// was saved meanwhile.
func (m *Manager) noteSignIn(token string, outcome claude.Outcome) {
	if saved, err := m.Dir.Secret(ClaudeToken); err != nil || saved != token {
		return
	}
	var err error
	switch outcome {
	case claude.AuthError:
		err = os.WriteFile(m.Dir.Path(signInRefused), nil, 0o600)
	case claude.Done, claude.Asked:
		if err = os.Remove(m.Dir.Path(signInRefused)); errors.Is(err, fs.ErrNotExist) {
			err = nil
		}
	}
	if err != nil {
		m.Log.Warn("could not note the state of the Claude sign-in", "error", err)
	}
}
