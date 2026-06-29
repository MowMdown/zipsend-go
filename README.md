# zipsend

A command-line tool written in Go that archives subfolders individually and transfers only the resulting archive files to a destination using rsync.

It is designed for exporting large directory trees as compressed archives while preserving ownership, permissions, ACLs, and extended attributes inside each archive.

## How it works

Given a source directory, zipsend expects the following structure:

```text
/mnt/cache/
  appdata/
    plex/
    nginx/
    immich/
  games/
    roms/
    saves/
  photos/
    2023/
    2024/
```

It archives each subfolder one level deep under every top-level directory.

For example:

- `appdata/plex` → `appdata/plex.tar.gz`
- `appdata/nginx` → `appdata/nginx.tar.gz`
- `games/roms` → `games/roms.tar.gz`

Archives are created alongside the original folders.

After all archives have been created, zipsend creates matching top-level directories at the destination (if necessary) and transfers **only the archive files**. The original directories are never transferred or deleted.

## Destination layout

Given:

```text
/mnt/cache/
  appdata/
    plex/
    nginx/
  games/
    roms/
```

After archiving:

```text
/mnt/cache/
  appdata/
    plex/
    nginx/
    plex.tar.zst
    nginx.tar.zst
  games/
    roms/
    roms.tar.zst
```

Destination:

```text
/mnt/disk5/
  appdata/
    plex.tar.zst
    nginx.tar.zst
  games/
    roms.tar.zst
```

Only the archive files are transferred.

## Requirements

- Go 1.21 or later
- `tar` available in `PATH`
- `rsync` available in `PATH`
- `zstd` available in `PATH` (only required when using `--c=zstd`)

## Building

```bash
go build -o zipsend zipsend.go
```

## Usage

```text
zipsend --src=<path> --dst=<path> [options]
```

### Required flags

| Flag | Description |
|------|-------------|
| `--src=<path>` | Source root directory. Subfolders one level deep under each top-level directory are individually archived. |
| `--dst=<path>` | Destination root directory. Matching top-level directories are created here and only the generated archive files are transferred. |

### Options

| Flag | Default | Description |
|------|---------|-------------|
| `--c=<compressor>` | `gzip` | Compressor to use. See compressor options below. |
| `--jobs=N` | `1` | Number of subfolders to archive in parallel. Each job runs its own archive process. |
| `--no-preserve` | off | Overwrite existing archives. Without this flag, any subfolder that already has an archive is skipped. |
| `--dry-run` | off | Preview what would be archived and transferred. No files are created or copied. |
| `--help` | | Print usage information. |

### Compressor options

| Value | Description |
|-------|-------------|
| `gzip` | Standard gzip compression. No additional dependencies. |
| `zstd` | zstd at default level 3. Good balance of speed and compression. |
| `zstd:N` | zstd at a specific level, where `N` is between 1 and 19. |

zstd level reference:

| Level | Characteristic |
|-------|----------------|
| `1` | Fastest, least compression |
| `3` | Default balance (same as `zstd`) |
| `6` | Better compression, moderate speed cost |
| `9` | Good compression, slower |
| `19` | Maximum compression, slowest |

When using multiple archive jobs with zstd, each archive process uses a single zstd thread (`-T1`) to avoid CPU contention. If running only one job, higher compression levels may provide better results.

## rsync behavior

After archiving completes, zipsend uses rsync to transfer **only archive files**.

Internally it uses:

```text
--numeric-ids
--no-recursive
--files-from=-
```

This means:

- only `*.tar.gz` or `*.tar.zst` files are transferred
- original directories are never copied
- destination directories are created automatically if they do not exist
- numeric ownership is preserved during transfer

## Examples

Preview what would happen with zstd level 9 and 4 parallel jobs:

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5 --c=zstd:9 --jobs=4 --dry-run
```

Run with default settings (gzip, 1 job):

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5
```

Run with zstd level 6 and 8 parallel jobs, overwriting any existing archives:

```bash
zipsend --src=/mnt/cache --dst=/mnt/disk5 --c=zstd:6 --jobs=8 --no-preserve
```

## Output

During Phase 1, each job prints immediately when it starts and again when it finishes:

```text
=== Phase 1: Archiving subfolders (4 jobs) ===

[START] /mnt/cache/appdata/plex (24.30 GB)
[START] /mnt/cache/appdata/nginx (45.20 MB)
[DONE]  /mnt/cache/appdata/nginx
          Raw size:   45.20 MB
          Compressed: 31.10 MB (31.2% smaller)
          -> /mnt/cache/appdata/nginx.tar.zst
[DONE]  /mnt/cache/appdata/plex
          Raw size:   24.30 GB
          Compressed: 18.70 GB (23.0% smaller)
          -> /mnt/cache/appdata/plex.tar.zst
```

After archiving, Phase 2 transfers the generated archives:

```text
=== Phase 2: Rsyncing to destination ===

[RSYNC] /mnt/cache/appdata/ -> /mnt/disk5/appdata/
[RSYNC] /mnt/cache/games/ -> /mnt/disk5/games/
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

When using `--dry-run`, the summary changes to "Would archive" and no compressed size is reported because no archives are created.

## Notes

- Archives are created alongside the original folders. Ensure the source disk has enough free space before running.
- Existing archives are skipped unless `--no-preserve` is specified.
- Only archive files are transferred to the destination. The original directories remain on the source.
- Destination top-level directories are created automatically, inheriting the source directory's permissions and ownership when first created.
- The rsync phase begins only after all archive jobs have completed.
- Errors during one archive do not stop remaining jobs from completing.