// Copyright (c) 2026, go-filesystems
// SPDX-License-Identifier: BSD-3-Clause

package ufs

import (
	"encoding/binary"
	"errors"
	"testing"
)

// TestMkfs_LegacyFields asserts the raw struct fs mask/shift fields that
// OpenBSD's boot libsa reads through blkoff()/fragroundup() (fs.h offsets
// 72, 76, 96, 1336, 1344) and that alternate superblocks match the primary
// on the fields fsck_ffs cmpsb() compares.
func TestMkfs_LegacyFields(t *testing.T) {
	cases := []struct {
		name string
		opts MkfsOptions
	}{
		{"4k-4k", MkfsOptions{BlockSize: 4096, FragmentSize: 4096}},
		{"32k-4k", MkfsOptions{BlockSize: 32768, FragmentSize: 4096}},
		{"16k-2k", MkfsOptions{BlockSize: 16384, FragmentSize: 2048}},
	}
	le := binary.LittleEndian
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			size := int64(40 << 20)
			img := make(memImg, size)
			fs, err := MkfsWith(img, size, c.opts)
			if err != nil {
				t.Fatal(err)
			}
			bsize, fsize := uint32(c.opts.BlockSize), uint32(c.opts.FragmentSize)
			frag := bsize / fsize
			shift := uint32(0)
			for f := frag; f > 1; f >>= 1 {
				shift++
			}
			sb := img[SblockUFS2 : SblockUFS2+SblockSize]
			if got, want := le.Uint32(sb[72:]), ^(bsize - 1); got != want {
				t.Errorf("fs_bmask = %#x, want %#x", got, want)
			}
			if got, want := le.Uint32(sb[76:]), ^(fsize - 1); got != want {
				t.Errorf("fs_fmask = %#x, want %#x", got, want)
			}
			if got := le.Uint32(sb[96:]); got != shift {
				t.Errorf("fs_fragshift = %d, want %d", got, shift)
			}
			if got, want := le.Uint64(sb[1336:]), uint64(bsize-1); got != want {
				t.Errorf("fs_qbmask = %#x, want %#x", got, want)
			}
			if got, want := le.Uint64(sb[1344:]), uint64(fsize-1); got != want {
				t.Errorf("fs_qfmask = %#x, want %#x", got, want)
			}
			if fs.sb.Ncg < 2 {
				t.Fatalf("need >= 2 cgs, got %d", fs.sb.Ncg)
			}
			// Last alternate must agree with the primary (cmpsb fields
			// are everything but time/size/summary counters).
			last := fs.sb.CgBase(fs.sb.Ncg-1) + int64(fs.sb.Sblkno)*int64(fs.sb.Fsize)
			alt := img[last : last+SblockSize]
			for _, r := range [][2]int{{8, 24}, {44, 60}, {72, 80}, {80, 88}, {96, 108}, {116, 124}, {184, 192}, {1372, 1376}} {
				if string(alt[r[0]:r[1]]) != string(sb[r[0]:r[1]]) {
					t.Errorf("alternate sb differs from primary in bytes [%d,%d)", r[0], r[1])
				}
			}
		})
	}
}

type failAt struct {
	memImg
	off int64
}

func (f failAt) WriteAt(p []byte, off int64) (int, error) {
	if off == f.off {
		return 0, errInjected
	}
	return f.memImg.WriteAt(p, off)
}

var errInjected = errors.New("injected write failure")

// TestWriteSuperblock_AlternateWriteError checks a failing alternate
// write is reported rather than swallowed.
func TestWriteSuperblock_AlternateWriteError(t *testing.T) {
	size := int64(40 << 20)
	img := make(memImg, size)
	fs, err := Mkfs(img, size)
	if err != nil {
		t.Fatal(err)
	}
	alt := fs.sb.CgBase(1) + int64(fs.sb.Sblkno)*int64(fs.sb.Fsize)
	fs.wa = failAt{img, alt}
	if err := fs.writeSuperblock(); !errors.Is(err, errInjected) {
		t.Fatalf("writeSuperblock = %v, want injected error", err)
	}
}

// TestMkfs_LastAlternateOddSizes uses sizes that are not a multiple of the
// cylinder-group size: the last group is either dropped (too short for its
// metadata, as newfs does) or kept, and in both cases the LAST alternate
// superblock must exist and match the primary. memImg fails any write
// that does not fit in the image. The edge of the drop condition,
// (dblkno+frag)*fsize, is computed from the geometry: one fragment below it
// the group is dropped, at it the group is kept.
func TestMkfs_LastAlternateOddSizes(t *testing.T) {
	const mib = 1 << 20
	const base = 40 * mib
	probe, err := Mkfs(make(memImg, base), base)
	if err != nil {
		t.Fatal(err)
	}
	fsize := int64(probe.sb.Fsize)
	cgSize := int64(probe.sb.Fpg) * fsize
	edge := int64(probe.sb.Dblkno+probe.sb.Frag) * fsize
	if base%cgSize != 0 {
		t.Fatalf("base %d is not a multiple of the group size %d", base, cgSize)
	}
	wantNcg := map[int64]uint32{}
	sizes := []int64{base + 4096, base + 64*1024, base + 300*1024, base + 700*1024, base + 1023*1024}
	for _, rem := range []int64{edge - fsize, edge} {
		sizes = append(sizes, base+rem)
		wantNcg[base+rem] = uint32(base/cgSize) + 1
	}
	wantNcg[base+edge-fsize]--
	for _, size := range sizes {
		img := make(memImg, size)
		fs, err := Mkfs(img, size)
		if err != nil {
			t.Fatalf("size %d: %v", size, err)
		}
		if want, ok := wantNcg[size]; ok && fs.sb.Ncg != want {
			t.Errorf("size %d: ncg = %d, want %d (edge %d)", size, fs.sb.Ncg, want, edge)
		}
		last := fs.sb.CgBase(fs.sb.Ncg-1) + int64(fs.sb.Sblkno)*int64(fs.sb.Fsize)
		if last+SblockSize > size {
			t.Fatalf("size %d: last alternate at %d does not fit", size, last)
		}
		prim := img[SblockUFS2 : SblockUFS2+SblockSize]
		alt := img[last : last+SblockSize]
		if binary.LittleEndian.Uint32(alt[1372:]) != MagicUFS2 {
			t.Errorf("size %d (ncg %d): last alternate has no magic", size, fs.sb.Ncg)
		}
		for _, r := range [][2]int{{8, 24}, {44, 60}, {72, 80}, {80, 88}, {96, 108}, {116, 124}, {184, 192}, {1336, 1352}} {
			if string(alt[r[0]:r[1]]) != string(prim[r[0]:r[1]]) {
				t.Errorf("size %d: last alternate differs in [%d,%d)", size, r[0], r[1])
			}
		}
	}
}
