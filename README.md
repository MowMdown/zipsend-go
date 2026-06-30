# zipsend

A command-line tool written in Go that archives directories into compressed tar archives and transfers only the resulting archive files to a destination using rsync.

It is designed for exporting large directory trees while preserving ownership, permissions, ACLs, and extended attributes inside each archive.

## How it works

By default, zipsend archives each **top-level directory** under the source directory.

Given:

```text
/mnt/cache
├── appdata/
├── games/
└── photos/
```

zipsend creates:

```text
/mnt/cache
├── appdata/
├── games/
├── photos/
├── appdata.tar.zst
├── games.tar.zst
└── photos.tar.zst
```

Only the generated archive files are transferred to the destination.

### Subfolder mode

Using `--sub` changes the behavior to archive the immediate subdirectories beneath each top-level directory.

Given:

```text
/mnt/cache
├── appdata/
│   ├── plex/
│   └── nginx/
└── games/
    ├── roms/
    └── saves/
```

zipsend creates:

```text
/mnt/cache
├── appdata/
│   ├── plex/
│   ├── nginx/
│   ├── plex.tar.zst
│   └── nginx.tar.zst
└── games/
    ├── roms/
    ├── saves/
    ├── roms.tar.zst
    └── saves.tar.zst
```

This matches the behavior of previous releases.

---

## Destination layout

### Default mode

Destination:

```text
/mnt/disk5
├── appdata.tar.zst
├── games.tar.zst
└── photos.tar.zst
```

### Using `--sub`

Destination:

```text
/mnt/disk5
├── appdata/
│   ├── plex.tar.zst
│   └── nginx.tar.zst
└── games/
    ├── roms.tar.zst
    └── saves.tar.zst
```

Only archive files are transferred.

---

## Requirements

- Go 1.21 or later
- `tar` available in `PATH`
- `rsync` available in `PATH`
- `zstd` available in `PATH` (only required when using `--c=zstd`)

---

## Building

```bash
go build -o zipsend zipsend.go
```

---

## Usage

```text
zipsend --src=<path> --dst=<path> [options]
```

### Required flags

| Flag | Description |
|------|-------------|
| `--src=<path>` | Source root directory. |
| `--dst=<path>` | Destination root directory. |

### Options

| Flag | Default | Description |
|------|---------|-------------|
| `--sub` | off | Archive immediate subdirectories instead of top-level directories. |
| `--c=<compressor>` | `gzip` | Compressor to use. See compressor options below. |
| `--jobs=N` | `1` | Number of folders to archive in parallel. Each job runs its own archive process. |
| `--overwrite` | off | Overwrite existing archives. Without this flag, folders with existing archives are skipped. |
| `--dry-run` | off | Preview what would be archived and transferred. No files are created or copied. |
| `--help` | | Print usage information. |

### Compressor options

| Value | Description |
|-------|-------------|
| `gzip` | Standard gzip compression. No additional dependencies. |
| `zstd` | zstd using the default level (3). |
| `zstd:N` | zstd at a specific level, where `N` is between 1 and 19. |

zstd level reference:

| Level | Characteristic |
|-------|----------------|
| `1` | Fastest, least compression |
| `3` | Default balance |
| `6` | Better compression, moderate speed cost |
| `9` | High compression |
| `19` | Maximum compression, slowest |

---

## rsync behavior

After archiving completes, zipsend transfers **only archive files** using rsync.

Internally it uses:

```text
--numeric-ids
--no-recursive
--files-from=-
```

### Default mode

The source root is synchronized directly to the destination root:

```text
/mnt/cache/
    ↓
/mnt/disk5/
```

Only archive files (`*.tar.gz` or `*.tar.zst`) are transferred.

### Using `--sub`

Top-level directories are not archived, instead all subdirectorires are individually archived, then copied over.

In both modes:

- only archive files are transferred
- original directories are never copied
- destination directories are created automatically if they do not exist
- numeric ownership is preserved during transfer

---

## Examples

Archive top-level directories (default behavior):

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5
```

Use zstd level 9 with four parallel jobs:

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5 --c=zstd:9 --jobs=4
```

Archive immediate subdirectories instead:

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5 --sub
```

Overwrite existing archives:

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5 --overwrite
```

Preview operations:

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5 --dry-run
```

---

## Output

Running:

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5 --c=zstd:9 --jobs=4
```

```text
=== Phase 1: Archiving folders (4 jobs) ===

[START] /mnt/cache/appdata (24.30 GB)

[DONE]  /mnt/cache/appdata
          Raw size:   24.30 GB
          Compressed: 18.70 GB (23.0% smaller)
          -> /mnt/cache/appdata.tar.zst

=== Phase 2: Rsyncing to destination ===

[RSYNC] /mnt/cache/appdata.tar.zst -> /mnt/disk5/appdata.tar.zst
```

Running:

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5 --c=zstd:9 --jobs=4 --sub
```

```text
=== Phase 1: Archiving folders (4 jobs) ===

[START] /mnt/cache/appdata/plexmediaserver (24.30 GB)

[DONE]  /mnt/cache/appdata
          Raw size:   24.30 GB
          Compressed: 18.70 GB (23.0% smaller)
          -> /mnt/cache/appdata/plexmediaserver.tar.zst

=== Phase 2: Rsyncing to destination ===

[RSYNC] /mnt/cache/appdata/plexmediaserver.tar.zst -> /mnt/disk5/appdata/plexmediaserver.tar.zst
```

A summary is printed at the end:

```text
=========================================
  Archived:                    12
  Skipped (archive exists):    0
  Errors:                      0
  Total raw size:              148.20 GB
  Total compressed size:       91.50 GB (38.3% smaller)
=========================================
```

When using `--dry-run`, the summary changes to **Would archive**, and no compressed-size statistics are reported because no archives are created.

---

## Notes

- By default, archives are created in the source root directory.
- When using `--sub`, archives are created alongside each archived subdirectory.
- Existing archives are skipped unless `--overwrite` is specified.
- Only archive files are transferred. Original directories remain on the source.
- Destination directories are created automatically, inheriting the source directory's permissions and ownership when first created.
- The rsync phase begins only after all archive jobs have completed.
- Errors during one archive do not stop remaining archive jobs from completing.
