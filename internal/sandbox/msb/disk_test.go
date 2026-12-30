package msb

import (
	"reflect"
	"testing"

	m "github.com/superradcompany/microsandbox/sdk/go"
)

// microsandbox refuses an existing volume when another size is asked for, so a
// task disk that is already there is mounted as it is.
func TestTaskDisk(t *testing.T) {
	want := m.Mount.NamedWith("v", m.MountOptions{}, m.NamedVolumeOptions{
		Mode: m.NamedVolumeEnsureExists, Kind: m.VolumeKindDisk, SizeMiB: 20 * 1024,
	})
	if got := taskDisk("v", 0, false); !reflect.DeepEqual(got, want) {
		t.Errorf("new disk: %+v", got)
	}
	if got := taskDisk("v", 0, true); !reflect.DeepEqual(got, m.Mount.Named("v", m.MountOptions{})) {
		t.Errorf("existing disk: %+v", got)
	}
}
