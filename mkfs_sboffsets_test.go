// Copyright (c) 2026, go-filesystems
// SPDX-License-Identifier: BSD-3-Clause

package ufs

import (
	"encoding/binary"
	"testing"
)

// TestSuperblockOffsetConstants pins every superblock offset constant to
// its position in OpenBSD sys/ufs/ffs/fs.h (struct fs on LP64, counted
// from fs_magic at 1372): fs_flags 1308 (fs_fscktime follows at 1312),
// fs_size 1080 and fs_dsize 1088 (int64, after fs_time at 1072), the
// int8 fs_fmod/fs_clean/fs_ronly at 208..210 and fs_cstotal at 1008.
func TestSuperblockOffsetConstants(t *testing.T) {
	for _, c := range []struct {
		name      string
		got, want int
	}{
		{"offFlags (fs_flags)", offFlags, 1308},
		{"offMaxsymlinklen", offMaxsymlinklen, 1320},
		{"offMaxfilesize", offMaxfilesize, 1328},
		{"offMagic", offMagic, 1372},
		{"sbOffFmod", sbOffFmod, 208},
		{"sbOffClean", sbOffClean, 209},
		{"sbOffRonly", sbOffRonly, 210},
		{"sbOffSize (fs_size)", sbOffSize, 1080},
		{"sbOffDsize (fs_dsize)", sbOffDsize, 1088},
		{"sbOffCstotalNdir", sbOffCstotalNdir, 1008},
		{"sbOffCstotalNbfree", sbOffCstotalNbfree, 1016},
		{"sbOffCstotalNifree", sbOffCstotalNifree, 1024},
		{"sbOffCstotalNffree", sbOffCstotalNffree, 1032},
	} {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
}

// TestMkfs_SizeDsizeWritten checks Mkfs writes fs_size and fs_dsize
// (int64 at 1080 and 1088), which it used to leave zero.
func TestMkfs_SizeDsizeWritten(t *testing.T) {
	size := int64(40 << 20)
	img := make(memImg, size)
	fs, err := Mkfs(img, size)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	sb := img[SblockUFS2 : SblockUFS2+SblockSize]
	wantSize := uint64(size / int64(fs.sb.Fsize))
	if got := le.Uint64(sb[1080:]); got != wantSize {
		t.Errorf("fs_size (1080) = %d, want %d", got, wantSize)
	}
	wantDsize := wantSize - uint64(fs.sb.Ncg)*uint64(fs.sb.Dblkno)
	if got := le.Uint64(sb[1088:]); got != wantDsize {
		t.Errorf("fs_dsize (1088) = %d, want %d", got, wantDsize)
	}
	// The last alternate superblock carries the same fs_size and fs_dsize
	// (fsck_ffs cmpsb() compares it with the primary).
	if fs.sb.Ncg < 2 {
		t.Fatalf("need >= 2 cgs, got %d", fs.sb.Ncg)
	}
	last := fs.sb.CgBase(fs.sb.Ncg-1) + int64(fs.sb.Sblkno)*int64(fs.sb.Fsize)
	alt := img[last : last+SblockSize]
	if string(alt[1080:1096]) != string(sb[1080:1096]) {
		t.Errorf("last alternate fs_size/fs_dsize = %x, primary %x", alt[1080:1096], sb[1080:1096])
	}
	if got := le.Uint64(alt[1080:]); got != wantSize {
		t.Errorf("last alternate fs_size = %d, want %d", got, wantSize)
	}
}

// TestSuperblockFlagsOffset writes a non-zero fs_flags and reads it back,
// asserting it lands at 1308 and leaves fs_fscktime (1312) alone.
func TestSuperblockFlagsOffset(t *testing.T) {
	size := int64(40 << 20)
	img := make(memImg, size)
	fs, err := Mkfs(img, size)
	if err != nil {
		t.Fatal(err)
	}
	fs.sb.Flags = 0x5
	if err := fs.writeSuperblock(); err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	sb := img[SblockUFS2 : SblockUFS2+SblockSize]
	if got := le.Uint32(sb[1308:]); got != 0x5 {
		t.Errorf("fs_flags (1308) = %#x, want 0x5", got)
	}
	if got := le.Uint32(sb[1312:]); got != 0 {
		t.Errorf("fs_fscktime (1312) = %#x, want 0", got)
	}
	back, err := parseSuperblock(sb)
	if err != nil {
		t.Fatal(err)
	}
	if back.Flags != 0x5 {
		t.Errorf("parsed Flags = %#x, want 0x5", back.Flags)
	}
}
