<p align="center"><img src="https://raw.githubusercontent.com/go-filesystems/brand/main/social/go-filesystems-ufs.png" alt="go-filesystems/ufs" width="720"></p>

# ufs

[![Go Reference](https://pkg.go.dev/badge/github.com/go-filesystems/ufs.svg)](https://pkg.go.dev/github.com/go-filesystems/ufs)
[![License: BSD-3-Clause](https://img.shields.io/badge/License-BSD%203--Clause-blue.svg)](https://opensource.org/licenses/BSD-3-Clause)
[![CI](https://github.com/go-filesystems/ufs/actions/workflows/ci.yml/badge.svg)](https://github.com/go-filesystems/ufs/actions/workflows/ci.yml)

Pure-Go driver for the FreeBSD UFS2 on-disk format. Reads and writes
both supported, with `Mkfs` to format a fresh image from scratch.

UFS is the FreeBSD name for the **Berkeley Fast File System (FFS)**; the
on-disk format is shared across the BSDs (FFSv1 = UFS1, FFSv2 = UFS2). This
driver therefore also reads **NetBSD / OpenBSD FFS** images — verified by
`TestInterop_MakefsFFS`, which builds FFSv1 and FFSv2 images with NetBSD's
`makefs` and reads them back.

## Status

Through sprint 2D: read + write + `Mkfs` + double-indirect on top of
the read-only surface from sprint 2A. Cross-validated against three
parallel UFS2 sources (pure-Go `Mkfs`, real FreeBSD `raw.xz`
extraction, docker oracle). Used by
[`cloud-boot/tamago-uefi`](https://github.com/cloud-boot/tamago-uefi)
Phase 3 to build the in-memory UFS2 partition consumed by FreeBSD's
`loader.efi` over Go-side `EFI_BLOCK_IO_PROTOCOL` +
`EFI_SIMPLE_FILE_SYSTEM_PROTOCOL` shims.

- No CGO.
- No external tools.
- No root privileges required.
- Compatible with FreeBSD 14.x UFS2 images (little-endian, 64-bit
  inode pointers).

## Supported on-disk features

| Area | Status | Notes |
|---|---:|---|
| Superblock decode | yes | Primary superblock at `SBLOCK_UFS2` (65536), falling back to `SBLOCK_UFS1` (8192). Both UFS1 (`ufs1_dinode`, 128 bytes, 32-bit pointers) and UFS2 are read; the write/`Mkfs` surface targets UFS2 only. |
| Inode decode | yes | `ufs2_dinode` (256 bytes) / `ufs1_dinode` (128 bytes) — mode, size, link count, direct/indirect pointers. |
| Directory walk | yes | Variable-length `direct` entries; 4-byte aligned reclen; vacant slot skipping. |
| File data (read) | yes | Direct (12) + single + double + triple indirect block traversal. `ErrUnsupportedIndirect` only fires beyond triple-indirect reach (i.e. beyond anything the on-disk format can address). |
| File data (write) | yes | Direct + single + double indirect; triple-indirect allocation is not yet implemented and returns `ErrFileTooLarge` beyond that reach (see `MkfsOptions.BlockSize` below to raise the ceiling). |
| Sparse holes | yes | Zero block pointer materialises as implicit zero-fill. |
| Symlinks (inline) | yes | "Fast" symlinks decoded directly from the inode's block-pointer area. |
| Symlinks (spilled) | yes | Falls back to reading a data block when `di_blocks > 0`. |
| Cycle protection | yes | `maxSymlinkHops = 32` before `ErrTooManyLinks`. |

## Write support

Sprint 2C-A adds a coherent-image writer on top of the read-only
surface from sprint 2A. The writer satisfies the same
`filesystem.Filesystem` interface — `WriteFile`, `MkDir`,
`DeleteFile`, `DeleteDir`, `Rename` — plus the optional `Symlinker`
capability, and exposes a `Mkfs(w, sizeBytes)` entry point that
formats a fresh UFS2 image into an empty backing store.

Constructors:

- `Open(rs, size)` — read-only handle.
- `OpenRW(rs, wa, size)` — read + write on an existing UFS2 image. A UFS1
  image is refused with `ErrUFS1ReadOnly` (wraps `ErrReadOnly`); open it with
  `Open`. A cylinder group with a bad magic or bitmap offsets outside its header
  block is refused with `ErrCorrupt`, as is freeing a block pointer outside the
  data area or not marked allocated.
- `Mkfs(rw, sizeBytes)` — fresh format with sprint-2C-A-compatible
  defaults (4 KiB block/fragment, one inode per 4 KiB); returns an
  `*FS` already open for read+write.
- `MkfsWith(rw, sizeBytes, opts MkfsOptions)` — explicit-geometry form
  of `Mkfs`. `MkfsOptions{BlockSize, FragmentSize, InodeDensity, Label}`
  lets a caller dial the block size up to 32 KiB (matching FreeBSD
  `newfs(8)`) to store files beyond the default single-indirect reach —
  32 KiB extends single-indirect to 16 MiB and engages double-indirect
  up to 8 GiB.
- Both write the legacy `struct fs` fields `fs_bmask`, `fs_fmask`,
  `fs_fragshift`, `fs_qbmask`, `fs_qfmask` (as OpenBSD `newfs` does; its
  boot loader reads them directly) and alternate superblocks in every
  cylinder group after the first, so `fsck_ffs` can compare the primary
  with the last alternate. As `newfs` does, a trailing cylinder group too
  short to hold its own metadata is dropped (its space stays unused).

Operations are flushed coherently — each individual call leaves the
on-disk image in a well-formed state (superblock + per-cg counters
+ inode bitmap + block bitmap all consistent). A crash mid-call
leaves a fresh-but-potentially-leaky filesystem rather than a torn
one.

**Soft updates / journaling are deliberately absent.** The on-disk
format does not require them — soft updates are a runtime
optimisation. FreeBSD's `fsck_ufs` will recover any UFS2 image we
produce on first mount. For our use case (producing a UFS2 boot
partition in-process from `tamago-uefi`) that is the correct
trade-off.

### Out of scope (sprint 2C-A / 2D)

- Triple-indirect block *allocation*. Writing is direct + single +
  double indirect only; a write needing triple-indirect returns
  `ErrFileTooLarge`. At the default 4 KiB block size that ceiling is
  ~2 MiB; at 32 KiB (`MkfsOptions{BlockSize: 32768}`) it's several GiB.
  Triple-indirect *reading* is supported (a real FreeBSD image with
  triple-indirect files reads back correctly).
- Cluster summary updates (`fs_clustersumoff`). These are an
  allocator-locality hint, not a correctness requirement.
- Extended attributes (`di_extb` / `di_extsize`).
- Snapshots, gjournal.

### Out of scope (sprint 2A — still applies)

- UFS1 *write*/`Mkfs` (read is supported — see the on-disk features
  table above; only the writer targets UFS2 exclusively).
- Metadata-checksum verification.

## Module

```
github.com/go-filesystems/ufs
```

## Usage

```go
import (
    "log"

    "github.com/go-filesystems/ufs"
)

func main() {
    fs, err := ufs.OpenFile("/path/to/rootfs.img")
    if err != nil {
        log.Fatal(err)
    }
    defer fs.Close()

    entries, _ := fs.ListDir("/boot")
    for _, e := range entries {
        log.Printf("%s (ino %d, type %d)", e.Name(), e.Inode(), e.FileType())
    }

    kernel, err := fs.ReadFile("/boot/kernel/kernel")
    if err != nil {
        log.Fatal(err)
    }
    log.Printf("kernel image: %d bytes", len(kernel))
}
```

`fs.OpenFile(path)` (the `filesystem.Opener` capability) returns a `File` whose
`ReadAt` reads only the blocks of the range asked for, so a server reads a few
bytes of a multi-gigabyte file without loading it: a 1 MiB read at 66 MiB of a
72 MiB file allocates 5.5 MB through it and 423 MB through `ReadFile`.

`Open(rs io.ReaderAt, size int64)` is the lower-level read-only
constructor when the caller already owns a backing store (e.g. an
EFI block-IO shim). `OpenRW` adds the writer side; `Mkfs` formats
a fresh image.

Building a boot partition from scratch:

```go
img := make([]byte, 16*1024*1024)
ba := newBackingArray(img) // any io.ReaderAt+io.WriterAt
fs, err := ufs.Mkfs(ba, int64(len(img)))
if err != nil {
    log.Fatal(err)
}
_ = fs.MkDir("/boot", 0o755)
_ = fs.MkDir("/boot/kernel", 0o755)
_ = fs.WriteFile("/boot/loader.conf", []byte("kernel=\"kernel\"\n"), 0o644)
_ = fs.WriteFile("/boot/kernel/kernel", kernelBytes, 0o755)
```

## Untrusted input

An image is attacker-controlled data. Every allocation a value in the image can
size is bounded before it happens, and a hostile image gets an error, not an
out-of-memory kill:

- a file is read block by block into a buffer that grows with what was read, so
  a file whose pointers lead past the image fails on the first missing block
  without having reserved its declared size;
- a sparse file legitimately reads back bigger than the image, so a read has a
  ceiling: `DefaultMaxFileBytes` (1 GiB), lowered with
  `(*FS).SetMaxFileBytes`. A read over it fails with an error wrapping
  `ufs.ErrTooLarge`, before anything is allocated;
- a symlink target is at most 4096 bytes;
- the cylinder-group headers are loaded one by one, not into a slice sized by
  `fs_ncg`;
- a block holds at most 8 fragments (`MAXFRAG`, FreeBSD `ufs/ffs/fs.h`).

`FuzzReadImage` drives the read surface; the regression tests are in
`bombs_test.go`.

## Errors

All errors returned by the driver are wrapped sentinels — compare
with `errors.Is`:

- `ErrReadOnly` — write-side method called on a handle opened via
  `Open` (read-only) rather than `OpenRW`/`Mkfs`/`MkfsWith`.
- `ErrNotFound` — path component missing.
- `ErrInvalidPath` — empty or relative path passed in.
- `ErrBadSuperblock` — wrong magic (neither UFS1 nor UFS2) or a
  sanity-check failure.
- `ErrUnsupportedIndirect` — file requires traversal beyond
  triple-indirect (beyond anything the on-disk format addresses).
- `ErrNotDirectory` / `ErrNotRegular` / `ErrNotSymlink` — type
  mismatch.
- `ErrTooManyLinks` — symlink chain exceeded 32 hops.
- `ErrNoSpace` — no free inode or block in any cylinder group.
- `ErrExists` — write-side target path already exists.
- `ErrNotEmpty` — `DeleteDir` on a non-empty directory.
- `ErrFileTooLarge` — file would require triple-indirect blocks,
  which the writer does not allocate (reading them back is fine).

## Tests

```
go test -race -coverprofile=cover.out ./...
go tool cover -func=cover.out | tail -1
```

Coverage as of release: ~96%. The remaining 4% is defensive
unreachable code and OS-fault paths (e.g. `os.File.Stat` failure
on an already-opened descriptor).

The test image is built deterministically in Go via
`buildFixture()` (see `fixture_test.go`) — no external `newfs` /
`makefs` dependency and no binary blob in the repo. Generation
procedure for a real-FreeBSD image is documented in
[`testdata/README.md`](testdata/README.md) for future sprints.

## References

- FreeBSD source — `sys/ufs/ffs/fs.h`, `sys/ufs/ufs/dinode.h`,
  `sys/ufs/ufs/dir.h`.
- The 4.4BSD design discussion of the Fast File System by Marshall
  McKusick et al.
