package vfs

import (
	"io"
	"sync"
)

// copyBufSize is the working buffer of a whole-file copy: large enough that
// syscalls are not the cost, small enough that several concurrent transfers
// stay cheap.
const copyBufSize = 128 << 10

// copyBufs reuses copy buffers. Copying a folder, packing and unpacking all
// move whole files, and each io.Copy would otherwise allocate its own 32 KiB
// buffer and hand it to the garbage collector.
var copyBufs = sync.Pool{New: func() any { b := make([]byte, copyBufSize); return &b }}

// copyBuffered copies src to dst through a pooled buffer.
func copyBuffered(dst io.Writer, src io.Reader) (int64, error) {
	bp := copyBufs.Get().(*[]byte)
	defer copyBufs.Put(bp)
	return io.CopyBuffer(dst, src, *bp)
}
