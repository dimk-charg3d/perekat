package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Two cores on one machine still talk over a real stream: the client of
// fsfjobs sends batches, the server answers them, and both directions carry a
// file larger than one chunk.
func TestFSClientBatches(t *testing.T) {
	a := newTestCoreID(t, "aaaaaaaa_aaaa_4aaa_aaaa_aaaaaaaaaaaa")
	b := newTestCoreID(t, "bbbbbbbb_bbbb_4bbb_bbbb_bbbbbbbbbbbb")
	pairCores(t, a, b)
	connectCores(t, a, b)
	// The stream layer is set up as the link is attached; wait for it so a
	// fast non-race build does not open before it exists.
	_ = muxOf(t, a, b.Self().DeviceID)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl, err := a.openFSClient(ctx, b.Self().DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()

	src := writeBenchFile(t, []byte("0123456789abcdef"))
	data, err := cl.ReadBatch(src, []fsRange{{Offset: 0, Length: 4}, {Offset: 8, Length: 4}})
	if err != nil || string(data) != "012389ab" {
		t.Fatalf("read batch = %q, %v", data, err)
	}

	dst := filepath.Join(t.TempDir(), "written.bin")
	if _, err := os.Create(dst); err != nil {
		t.Fatal(err)
	}
	if err := cl.WriteBatch(dst, []fsWrite{{Offset: 0, Data: []byte("abcd")}, {Offset: 4, Data: []byte("efgh")}}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "abcdefgh" {
		t.Fatalf("written file = %q, %v", got, err)
	}
}
