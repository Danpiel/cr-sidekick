package autostart

import (
	"fmt"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"
)

// The test works in keys of its own, never in the user's Run key.
func testEntries(t *testing.T) entries {
	t.Helper()
	root := fmt.Sprintf(`Software\CR Sidekick test %d`, os.Getpid())
	e := entries{run: root + `\Run`, approved: root + `\Approved`}
	for _, path := range []string{root, e.run, e.approved} {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
		require.NoError(t, err)
		require.NoError(t, k.Close())
	}
	t.Cleanup(func() {
		for _, path := range []string{e.run, e.approved, root} {
			require.NoError(t, registry.DeleteKey(registry.CURRENT_USER, path))
		}
	})
	return e
}

func TestTheOldEntryMovesToTheNewName(t *testing.T) {
	e := testEntries(t)
	run, err := registry.OpenKey(registry.CURRENT_USER, e.run, registry.ALL_ACCESS)
	require.NoError(t, err)
	defer run.Close()
	approved, err := registry.OpenKey(registry.CURRENT_USER, e.approved, registry.ALL_ACCESS)
	require.NoError(t, err)
	defer approved.Close()

	require.False(t, e.enabled())
	require.NoError(t, run.SetStringValue("com.chronicle.uploader", `"C:\old\chronicle-sidekick.exe" --background`))
	off := []byte{3, 0, 0, 0, 1, 2, 3, 4, 5, 6, 7, 8}
	require.NoError(t, approved.SetBinaryValue("com.chronicle.uploader", off))
	require.True(t, e.enabled(), "the old name counts until it is moved")

	require.NoError(t, e.set(true, `C:\new\cr-sidekick.exe`))
	value, _, err := run.GetStringValue("CR Sidekick")
	require.NoError(t, err)
	require.Equal(t, `"C:\new\cr-sidekick.exe" --background`, value)
	kept, _, err := approved.GetBinaryValue("CR Sidekick")
	require.NoError(t, err)
	require.Equal(t, off, kept, "switched off in Task Manager stays switched off")
	for _, k := range []registry.Key{run, approved} {
		names, err := k.ReadValueNames(-1)
		require.NoError(t, err)
		require.Equal(t, []string{"CR Sidekick"}, names)
	}

	require.NoError(t, run.SetStringValue("com.chronicle.uploader", "old"))
	require.NoError(t, e.set(false, ""))
	require.False(t, e.enabled())
	require.NoError(t, e.set(false, ""), "off already")
}
