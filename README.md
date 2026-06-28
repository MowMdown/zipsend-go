# zipsend

A command-line tool written in Go that archives subfolders individually and rsyncs them to a destination. It is designed for transferring large directory trees across disks or mounts while preserving file ownership, permissions, ACLs, and extended attributes.

## How it works

Given a source directory, zipsend expects the following structure:

```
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

It will archive each subfolder one level deep under each top-level directory. For example, `appdata/plex` becomes `appdata/plex.tar.gz`. Once all archiving is complete, each top-level directory is rsynced to the destination.

Nothing is deleted at any point. Archives are created in place inside the source directory alongside the original folders.

## Requirements

- Go 1.21 or later
- `tar` available in PATH
- `rsync` available in PATH
- `zstd` available in PATH (only required if using `--c=zstd`)

## Building

```bash
go build -o zipsend zipsend.go
```

## Usage

```
zipsend --src=<path> --dst=<path> [options]
```

### Required flags

| Flag | Description |
|------|-------------|
| `--src=<path>` | Source root directory. Subfolders one level deep under each top-level dir will be individually archived. |
| `--dst=<path>` | Destination root directory. Top-level dirs are rsynced here after all archiving is complete. |

### Options

| Flag | Default | Description |
|------|---------|-------------|
| `--c=<compressor>` | `gzip` | Compressor to use. See compressor options below. |
| `--jobs=N` | `1` | Number of subfolders to archive in parallel. Each job runs its own archive process. |
| `--no-preserve` | off | Overwrite existing archives. Without this flag, any subfolder that already has an archive is skipped. |
| `--dry-run` | off | Preview what would be archived and rsynced. No files are created or transferred. |
| `--help` | | Print usage information. |

### Compressor options

| Value | Description |
|-------|-------------|
| `gzip` | Standard gzip compression. No additional dependencies. |
| `zstd` | zstd at default level 3. Good balance of speed and compression. |
| `zstd:N` | zstd at a specific level, where N is between 1 and 19. |

zstd level reference:

| Level | Characteristic |
|-------|----------------|
| 1 | Fastest, least compression |
| 3 | Default balance (same as `zstd` with no level) |
| 6 | Noticeably better compression, moderate speed cost |
| 9 | Good compression, slower |
| 19 | Maximum compression, slowest |

When using `--jobs` with zstd, each job uses a single zstd thread (`-T1`) to avoid CPU contention between parallel jobs. If you are running a single job, you may want to consider using `zstd:N` with a higher level instead.

### rsync flags used

All rsync transfers use the following flags:

```
-aHAXx --numeric-ids
```

- `-a` archive mode: preserves permissions, timestamps, symlinks, owner, group
- `-H` preserves hard links
- `-A` preserves ACLs
- `-X` preserves extended attributes
- `-x` does not cross filesystem boundaries
- `--numeric-ids` transfers numeric user and group IDs without mapping to names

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

```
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

After archiving, Phase 2 rsyncs each top-level directory:

```
=== Phase 2: Rsyncing to destination ===

[RSYNC] /mnt/cache/appdata/ -> /mnt/disk5/appdata/
[RSYNC] /mnt/cache/games/ -> /mnt/disk5/games/
```

A summary is printed at the end:

```
=========================================
  Archived:                    12
  Skipped (archive exists):    0
  Errors:                      0
  Total raw size:              148.20 GB
  Total compressed size:       91.50 GB (38.3% smaller)
=========================================
```

## Notes

- Archives are created in place inside the source directory. Ensure the source disk has enough free space to hold the compressed archives before rsyncing.
- If an archive already exists for a subfolder, it is skipped unless `--no-preserve` is passed.
- The rsync phase runs sequentially after all archiving is complete, one top-level directory at a time.
- Errors during archiving are reported but do not stop remaining jobs from completing.
