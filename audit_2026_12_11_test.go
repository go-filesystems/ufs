// Copyright (c) 2026, go-filesystems
// SPDX-License-Identifier: BSD-3-Clause

package ufs

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"testing"
	"time"
)

func auditFixImage(t *testing.T) (*memImage, int) {
	t.Helper()
	const size = 8 * 1024 * 1024
	img := newMemImage(size)
	fs, err := Mkfs(img, size)
	if err != nil {
		t.Fatalf("Mkfs: %v", err)
	}
	if err := fs.WriteFile("/victim.bin", bytes.Repeat([]byte{0xAA}, 4096), 0o644); err != nil {
		t.Fatalf("WriteFile victim: %v", err)
	}
	if err := fs.WriteFile("/evil.txt", []byte("evil"), 0o644); err != nil {
		t.Fatalf("WriteFile evil: %v", err)
	}
	return &memImage{buf: img.Bytes()}, size
}

func auditNoPanic(f func() error) (err error, panicked string) {
	defer func() {
		if r := recover(); r != nil {
			panicked = fmt.Sprint(r)
		}
	}()
	return f(), ""
}

// Each of atime/mtime/ctime/birthtime and its nsec field must be stored at its
// own offset (struct ufs2_dinode), with a non-zero nanosecond value.
func TestStampTimeAllFieldsIndependent(t *testing.T) {
	var raw [InodeSize]byte
	ts := []struct {
		sec, nsec int
		t         time.Time
	}{
		{inoOffAtime, inoOffAtimensec, time.Unix(1000, 111)},
		{inoOffMtime, inoOffMtimensec, time.Unix(2000, 222)},
		{inoOffCtime, inoOffCtimensec, time.Unix(3000, 333)},
		{inoOffBirth, inoOffBirthnsec, time.Unix(4000, 444)},
	}
	for _, c := range ts {
		stampTime(raw[:], c.sec, c.t)
	}
	le := binary.LittleEndian
	for _, c := range ts {
		if got := int64(le.Uint64(raw[c.sec:])); got != c.t.Unix() {
			t.Errorf("sec@%d = %d, want %d", c.sec, got, c.t.Unix())
		}
		if got := int(le.Uint32(raw[c.nsec:])); got != c.t.Nanosecond() {
			t.Errorf("nsec@%d = %d, want %d", c.nsec, got, c.t.Nanosecond())
		}
	}
}

// Chtimes with non-zero nanoseconds must not disturb birthtime or the other
// seconds fields, and must round-trip through the image.
func TestChtimesNanosecondsDoNotCorruptBirthtime(t *testing.T) {
	mi, size := auditFixImage(t)
	fs, err := OpenRW(mi, mi, int64(size))
	if err != nil {
		t.Fatal(err)
	}
	ino, before, err := resolve(fs.rs, fs.sb, "/victim.bin", false)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	birth := le.Uint64(before.Raw[inoOffBirth:])
	at := time.Unix(1_700_000_000, 123456789)
	mt := time.Unix(1_700_000_100, 987654321)
	if err := fs.Chtimes("/victim.bin", at, mt); err != nil {
		t.Fatal(err)
	}
	off := fs.sb.InodeOffset(ino)
	raw := mi.buf[off : off+InodeSize]
	if got := le.Uint64(raw[inoOffBirth:]); got != birth {
		t.Errorf("birthtime changed: %d -> %d", birth, got)
	}
	if got := int64(le.Uint64(raw[inoOffAtime:])); got != at.Unix() {
		t.Errorf("atime sec = %d", got)
	}
	if got := int64(le.Uint64(raw[inoOffMtime:])); got != mt.Unix() {
		t.Errorf("mtime sec = %d", got)
	}
	if got := le.Uint32(raw[inoOffAtimensec:]); got != 123456789 {
		t.Errorf("atimensec = %d", got)
	}
	if got := le.Uint32(raw[inoOffMtimensec:]); got != 987654321 {
		t.Errorf("mtimensec = %d", got)
	}
	// ctime was refreshed to now (seconds recent, nsec its own field).
	if got := int64(le.Uint64(raw[inoOffCtime:])); got < time.Now().Add(-time.Minute).Unix() {
		t.Errorf("ctime sec = %d not refreshed", got)
	}
}

// OpenRW refuses UFS1 and leaves the image byte-identical.
func TestOpenRWRefusesUFS1(t *testing.T) {
	mi := &memImage{buf: buildUFS1Fixture()}
	size := len(mi.buf)
	if sb, err := ReadSuperblock(mi); err != nil || !sb.IsUFS1 {
		t.Fatalf("fixture is not UFS1 (err=%v)", err)
	}
	snap := append([]byte(nil), mi.buf...)
	_, err := OpenRW(mi, mi, int64(size))
	if !errors.Is(err, ErrUFS1ReadOnly) || !errors.Is(err, ErrReadOnly) {
		t.Fatalf("OpenRW on UFS1: err = %v, want ErrUFS1ReadOnly", err)
	}
	if !bytes.Equal(snap, mi.buf) {
		t.Fatal("image modified by refused OpenRW")
	}
}

// di_db[0] outside every cylinder group must be refused, not panic.
func TestDeleteHostileBlockPointerRefused(t *testing.T) {
	mi, size := auditFixImage(t)
	fs, err := OpenRW(mi, mi, int64(size))
	if err != nil {
		t.Fatal(err)
	}
	ino, _, err := resolve(fs.rs, fs.sb, "/evil.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint64(mi.buf[fs.sb.InodeOffset(ino)+inoOffDirect:], 0x7fffffff)
	err, p := auditNoPanic(func() error { return fs.DeleteFile("/evil.txt") })
	if p != "" {
		t.Fatalf("panicked: %s", p)
	}
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v, want ErrCorrupt", err)
	}
}

// A pointer into the cg metadata area (below Dblkno) or at a free fragment is
// refused rather than freed.
func TestDeleteMetadataAndFreePointersRefused(t *testing.T) {
	for name, ptr := range map[string]func(fs *FS) uint64{
		"metadata": func(fs *FS) uint64 { return 1 },
		"free":     func(fs *FS) uint64 { return uint64(fs.sb.Fpg) - uint64(fs.sb.Frag) },
	} {
		t.Run(name, func(t *testing.T) {
			mi, size := auditFixImage(t)
			fs, err := OpenRW(mi, mi, int64(size))
			if err != nil {
				t.Fatal(err)
			}
			ino, _, err := resolve(fs.rs, fs.sb, "/evil.txt", false)
			if err != nil {
				t.Fatal(err)
			}
			binary.LittleEndian.PutUint64(mi.buf[fs.sb.InodeOffset(ino)+inoOffDirect:], ptr(fs))
			err, p := auditNoPanic(func() error { return fs.DeleteFile("/evil.txt") })
			if p != "" {
				t.Fatalf("panicked: %s", p)
			}
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("err = %v, want ErrCorrupt", err)
			}
		})
	}
}

// A cg_iusedoff / cg_freeoff past the header block, or a bad cg magic, is
// refused at OpenRW.
func TestOpenRWRefusesHostileCgHeader(t *testing.T) {
	for _, tc := range []struct {
		name string
		off  int
		val  uint32
	}{
		{"iusedoff", cgOffIusedoff, 0x7ffffff0},
		{"freeoff", cgOffFreeoff, 0x7ffffff0},
		{"magic", cgOffMagic, 0xdeadbeef},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mi, size := auditFixImage(t)
			ro, err := OpenRW(mi, mi, int64(size))
			if err != nil {
				t.Fatal(err)
			}
			cgOff := ro.sb.CgBase(0) + int64(ro.sb.Cblkno)*int64(ro.sb.Fsize)
			binary.LittleEndian.PutUint32(mi.buf[cgOff+int64(tc.off):], tc.val)
			_, err = OpenRW(mi, mi, int64(size))
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("err = %v, want ErrCorrupt", err)
			}
		})
	}
}

// Dirent damage variants against both the append and the remove paths: every
// one is refused with an error, never a panic, and never accepted.
func TestHostileDirentVariantsRefused(t *testing.T) {
	type damage struct {
		name  string
		apply func(blk []byte)
	}
	le := binary.LittleEndian
	for _, d := range []damage{
		{"reclen-past-block", func(b []byte) { le.PutUint16(b[4:], 0xfff0) }},
		{"reclen-unaligned", func(b []byte) { le.PutUint16(b[4:], 13) }},
		{"namlen-past-reclen", func(b []byte) { b[7] = 255; le.PutUint16(b[4:], 12) }},
	} {
		for _, op := range []string{"append", "remove"} {
			t.Run(d.name+"/"+op, func(t *testing.T) {
				mi, size := auditFixImage(t)
				fs, err := OpenRW(mi, mi, int64(size))
				if err != nil {
					t.Fatal(err)
				}
				_, root, err := resolve(fs.rs, fs.sb, "/", false)
				if err != nil {
					t.Fatal(err)
				}
				d.apply(mi.buf[fs.sb.FragOffset(root.Direct[0]):])
				err, p := auditNoPanic(func() error {
					if op == "append" {
						return fs.WriteFile("/more.txt", []byte("x"), 0o644)
					}
					_, _, e := fs.dirRemoveEntry(2, root, "zz-absent")
					return e
				})
				if p != "" {
					t.Fatalf("panicked: %s", p)
				}
				// The append path is also guarded by ParseDirents upstream,
				// which has its own error; the remove path reads raw.
				if err == nil || (op == "remove" && !errors.Is(err, ErrCorrupt)) {
					t.Fatalf("err = %v, want a refusal (ErrCorrupt on remove)", err)
				}
			})
		}
	}
}

// A directory whose size is not a whole number of blocks, with a record
// length reaching past the data read, is refused rather than sliced out of range.
func TestDirRemoveShortDirectoryRefused(t *testing.T) {
	mi, size := auditFixImage(t)
	fs, err := OpenRW(mi, mi, int64(size))
	if err != nil {
		t.Fatal(err)
	}
	_, root, err := resolve(fs.rs, fs.sb, "/", false)
	if err != nil {
		t.Fatal(err)
	}
	short := *root
	short.Size = 100
	binary.LittleEndian.PutUint16(mi.buf[fs.sb.FragOffset(root.Direct[0]):][4:], 512)
	err, p := auditNoPanic(func() error {
		_, _, e := fs.dirRemoveEntry(2, &short, "zz-absent")
		return e
	})
	if p != "" {
		t.Fatalf("panicked: %s", p)
	}
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v, want ErrCorrupt", err)
	}
}

// Direct calls to the allocator with out-of-range arguments are refused.
func TestAllocatorRefusesOutOfRangeArguments(t *testing.T) {
	mi, size := auditFixImage(t)
	fs, err := OpenRW(mi, mi, int64(size))
	if err != nil {
		t.Fatal(err)
	}
	good := uint64(fs.sb.Fpg) - uint64(fs.sb.Frag)
	for name, f := range map[string]func() error{
		"freeInode-past-last-cg": func() error { return fs.alloc.freeInode(uint64(fs.sb.Ipg)*uint64(len(fs.alloc.cg))+1, false) },
		"freeBlock-zero-frags":   func() error { return fs.alloc.freeBlock(good, 0) },
		"freeBlock-negative":     func() error { return fs.alloc.freeBlock(good, -1) },
		"freeBlock-too-many":     func() error { return fs.alloc.freeBlock(good, int(fs.sb.Frag)+1) },
	} {
		err, p := auditNoPanic(f)
		if p != "" {
			t.Errorf("%s: panicked: %s", name, p)
		}
		if !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: err = %v, want ErrCorrupt", name, err)
		}
	}
}

// A superblock whose Dblkno lies outside the cylinder group is refused when
// the allocator loads.
func TestLoadAllocatorRefusesBadDblkno(t *testing.T) {
	for _, d := range []int32{-1, 1 << 30} {
		mi, size := auditFixImage(t)
		fs, err := OpenRW(mi, mi, int64(size))
		if err != nil {
			t.Fatal(err)
		}
		fs.sb.Dblkno = d
		if _, err := loadAllocator(fs); !errors.Is(err, ErrCorrupt) {
			t.Errorf("Dblkno=%d: err = %v, want ErrCorrupt", d, err)
		}
	}
}
