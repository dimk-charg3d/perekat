//go:build phone

package desktop

import (
	"os"
	"testing"

	"github.com/charg3d/perekat/internal/phonehost"
)

// TestDownloadsDirFallback guards the empty-folder bug: before the Android
// application reports its downloads folder, settings must still get an
// existing writable path instead of "".
func TestDownloadsDirFallback(t *testing.T) {
	phonehost.SetDownloadDir("")
	t.Cleanup(func() { phonehost.SetDownloadDir("") })
	if got := DownloadsDir(); got == "" {
		t.Fatal("DownloadsDir() is empty with no folder reported")
	} else if info, err := os.Stat(got); err != nil || !info.IsDir() {
		t.Fatalf("DownloadsDir() = %q, which is not a folder: %v", got, err)
	}

	phonehost.SetDownloadDir(t.TempDir())
	want := phonehost.DownloadDir()
	if got := DownloadsDir(); got != want {
		t.Fatalf("DownloadsDir() = %q, want the reported %q", got, want)
	}
}
