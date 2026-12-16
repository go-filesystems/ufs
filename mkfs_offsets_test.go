// Copyright (c) 2026, go-filesystems
// SPDX-License-Identifier: BSD-3-Clause

package ufs

import (
	"encoding/binary"
	"fmt"
	"testing"
)

// memImg is a minimal ReaderAt/WriterAt over a byte slice. A read or write
// that starts or ends outside the image is an error, never a silent
// truncation.
type memImg []byte

func (m memImg) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > int64(len(m)) {
		return 0, fmt.Errorf("memImg: read [%d,%d) outside image of %d bytes", off, off+int64(len(p)), len(m))
	}
	return copy(p, m[off:]), nil
}

func (m memImg) WriteAt(p []byte, off int64) (int, error) {
	if off < 0 || off+int64(len(p)) > int64(len(m)) {
		return 0, fmt.Errorf("memImg: write [%d,%d) outside image of %d bytes", off, off+int64(len(p)), len(m))
	}
	return copy(m[off:], p), nil
}

// TestMkfs_CleanAndCstotalOffsets pins fs_clean (byte 209) and the int64
// fs_cstotal counters (1008, 1016, 1024, 1032) of struct fs, as laid out
// in OpenBSD sys/ufs/ffs/fs.h and FreeBSD sys/ufs/ffs/fs.h. The old code
// wrote a 1 at 1304 (FreeBSD fs_ckhash, OpenBSD fs_sparecon) and 32-bit
// counters at 1192+ (inside fs_snapinum).
func TestMkfs_CleanAndCstotalOffsets(t *testing.T) {
	const size = 8 << 20
	img := make(memImg, size)
	fs, err := Mkfs(img, size)
	if err != nil {
		t.Fatal(err)
	}
	sb := img[SblockUFS2 : SblockUFS2+SblockSize]
	le := binary.LittleEndian
	if sb[209] != 1 {
		t.Errorf("fs_clean (209) = %d, want 1", sb[209])
	}
	for _, off := range []int{1304, 1308} {
		if sb[off] != 0 {
			t.Errorf("byte %d = %d, want 0 (not fs_clean)", off, sb[off])
		}
	}
	var ndir, nbfree, nifree, nffree uint64
	for cg := uint32(0); cg < fs.sb.Ncg; cg++ {
		h := fs.alloc.cg[cg]
		ndir += uint64(le.Uint32(h[cgOffCs+0:]))
		nbfree += uint64(le.Uint32(h[cgOffCs+4:]))
		nifree += uint64(le.Uint32(h[cgOffCs+8:]))
		nffree += uint64(le.Uint32(h[cgOffCs+12:]))
	}
	if ndir != 1 || nbfree == 0 || nifree == 0 {
		t.Fatalf("implausible totals ndir=%d nbfree=%d nifree=%d", ndir, nbfree, nifree)
	}
	for _, c := range []struct {
		name string
		off  int
		want uint64
	}{{"cs_ndir", 1008, ndir}, {"cs_nbfree", 1016, nbfree}, {"cs_nifree", 1024, nifree}, {"cs_nffree", 1032, nffree}} {
		if got := le.Uint64(sb[c.off:]); got != c.want {
			t.Errorf("fs_cstotal.%s (%d) = %d, want %d", c.name, c.off, got, c.want)
		}
	}
	for _, off := range []int{1192, 1196, 1200, 1204} {
		if le.Uint32(sb[off:]) != 0 {
			t.Errorf("offset %d (fs_snapinum) is non-zero", off)
		}
	}
}
