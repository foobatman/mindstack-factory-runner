package uplink

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/foobatman/mindstack-factory-runner/internal/config"
	"github.com/foobatman/mindstack-factory-runner/protocol"
)

// ErrOtherControlPlane means that the server at an address is not the control plane
// that this Mac is enrolled with.
var ErrOtherControlPlane = errors.New("another control plane answers there, or something that is none")

var errNotEnrolled = errors.New("this Mac is not connected to a control plane")

// Move has this Mac reach the control plane that it is enrolled with at another
// address. The server there first proves that it has the same key and is meant to be at
// that address, so nothing but the address changes, and tasks go on. A runner that is
// running notices by itself.
func Move(ctx context.Context, dir config.Dir, address string) error {
	base, err := CheckURL(address)
	if err != nil {
		return err
	}
	id, err := Load(dir)
	if err != nil {
		return err
	}
	if id == nil {
		return errNotEnrolled
	}
	if id.Copied() {
		return errors.New(CopiedProblem)
	}
	_, err = challenge(ctx, base, protocol.KeyPin(id.ControlKey))
	if errors.Is(err, protocol.ErrOtherKey) {
		return fmt.Errorf("%w: %s", ErrOtherControlPlane, base)
	}
	if err != nil {
		return err
	}
	// The answer took a while, and the enrollment may have ended meanwhile.
	now, err := Load(dir)
	if err != nil {
		return err
	}
	if now == nil || !now.same(id) {
		return errors.New("this Mac's connection changed meanwhile: try again")
	}
	now.URL = base
	return config.WriteJSON(identityPath(dir), now)
}

// Switch enrolls this Mac with another control plane, and then tells the one before to
// stop trusting it. Until the new one has accepted the code, the old enrollment stays as
// it is. That the old one could not be told does not undo anything: see untold.
func Switch(ctx context.Context, dir config.Dir, address, pin, code, version string) (e *Enrollment, untold, err error) {
	old, err := Load(dir)
	if err != nil {
		return nil, nil, err
	}
	if old == nil {
		return nil, nil, errNotEnrolled
	}
	key, keyErr := deviceKey(dir) // enrolling replaces it
	if e, err = Enroll(ctx, dir, address, pin, code, version); err != nil {
		return nil, nil, err
	}
	if old.Copied() { // it would cut off the Mac that the folder came from
		return e, nil, nil
	}
	if keyErr != nil {
		return e, keyErr, nil
	}
	untold = revoke(ctx, dir, old, key)
	os.Remove(unenrollingPath(dir)) // it stops counting by itself after a minute
	return e, untold, nil
}
