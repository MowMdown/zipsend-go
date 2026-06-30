package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
)

type config struct {
	src        string
	dst        string
	compressor string
	zstdLevel  int
	overwrite  bool
	dryRun     bool
	jobs       int
	subDirs    bool
	extract    bool
}

type workItem struct {
	sub         string
	archivePath string
	size        int64
}

type extractItem struct {
	archivePath string // full path to archive in --src
	finalDir    string // the folder that will end up containing the archive's files (dst/<basename>) — used for skip checks and display
}

type result struct {
	sub         string
	archivePath string
	rawSize     int64
	compressed  int64
	err         error
}

func main() {
	src := flag.String("src", "", "Source directory (e.g. /mnt/cache)")
	help := flag.Bool("help", false, "Show this help message")
	dst := flag.String("dst", "", "Destination directory (e.g. /mnt/disk5)")
	comp := flag.String("c", "gzip", "Compressor: gzip or zstd")
	overwrite := flag.Bool("overwrite", false, "Overwrite existing folders/archives (default: skip)")
	dryRun := flag.Bool("dry-run", false, "Preview actions without doing anything")
	jobs := flag.Int("jobs", 1, "Number of parallel jobs (default: 1)")
	subDirs := flag.Bool("sub", false, "Archive subfolders one level deep instead of top-level folders")
	extract := flag.Bool("extract", false, "Extract archives from --src into --dst")

	flag.Usage = func() {
		fmt.Print(`
zipsend — archive folders and rsync them to a destination, or extract archives back

USAGE:
zipsend --src=<path> --dst=<path> [options]

REQUIRED:
--src=<path>       Source root directory.
                   Archive mode: top-level dirs are individually archived.
                   Extract mode: flat directory of archives to extract.

--dst=<path>       Destination root directory.
                   Archive mode: archives are rsynced here after creation.
                   Extract mode: archives are extracted here, each into a
                   named subfolder matching the archive name.

OPTIONS:
--extract          Extract archives from --src into --dst instead of archiving.
                   Scans --src for .tar.gz and .tar.zst files and extracts each
                   into --dst/<basename>/ (e.g. someapp.tar.gz -> dst/someapp/).
                   Respects --overwrite, --dry-run, and --jobs.

--sub              Archive mode only: archive subfolders one level deep
                   under each top-level directory instead of the top-level
                   directories themselves.

--c=<compressor>   Archive mode only. Compressor to use. One of:
                     gzip        standard gzip (default)
                     zstd        zstd at default level 3
                     zstd:N      zstd at level N, where N is 1-19
                                 1  = fastest, least compression
                                 3  = default balance
                                 9  = good compression
                                 19 = maximum compression, slowest

--jobs=N           Number of folders to archive/extract in parallel (default: 1)

--overwrite        Overwrite existing archives or extracted folders.
                   Without this flag, existing targets are skipped.

--dry-run          Preview what would be archived/extracted.
                   No files are created or transferred.

--help             Show this help message.

EXAMPLES:
# Archive top-level dirs in cache to disk5 using zstd
zipsend --src=/mnt/cache --dst=/mnt/disk5 --c=zstd:9 --jobs=4

# Archive sub-folders one level deep instead of top-level dirs
zipsend --src=/mnt/cache --dst=/mnt/disk5 --sub

# Extract archives from disk5/appdata back into cache/appdata
zipsend --extract --src=/mnt/disk5/appdata --dst=/mnt/cache/appdata --jobs=4
	`)
	}

	flag.Parse()

	if *help {
		flag.Usage()
		os.Exit(0)
	}

	if *src == "" || *dst == "" {
		fmt.Fprintln(os.Stderr, "Error: --src and --dst are required")
		flag.Usage()
		os.Exit(1)
	}

	if *jobs < 1 {
		fmt.Fprintln(os.Stderr, "Error: --jobs must be >= 1")
		os.Exit(1)
	}

	// Parse --c flag: "gzip", "zstd", or "zstd:N" (N = 1-19)
	// Not used in extract mode but parsed regardless for consistency.
	compName, zstdLevel, err := parseCompressor(*comp)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}

	cfg := config{
		src:        filepath.Clean(*src),
		dst:        filepath.Clean(*dst),
		compressor: compName,
		zstdLevel:  zstdLevel,
		overwrite:  *overwrite,
		dryRun:     *dryRun,
		jobs:       *jobs,
		subDirs:    *subDirs,
		extract:    *extract,
	}

	if cfg.dryRun {
		fmt.Println("=== DRY RUN — no files will be created or transferred ===")
		fmt.Println()
	}

	if cfg.extract {
		runExtract(cfg)
	} else {
		runArchive(cfg)
	}
}

// ---------------------------------------------------------------------------
// Extract mode
// ---------------------------------------------------------------------------

// scanArchives scans srcDir (non-recursively) for .tar.gz / .tar.zst files
// and returns one extractItem per archive, with dstDir computed under dst.
func scanArchives(srcDir, dst string) ([]extractItem, error) {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return nil, err
	}

	var items []extractItem
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".tar.gz") && !strings.HasSuffix(name, ".tar.zst") {
			continue
		}
		// Strip the archive extension to get the output folder name
		base := strings.TrimSuffix(strings.TrimSuffix(name, ".tar.zst"), ".tar.gz")
		items = append(items, extractItem{
			archivePath: filepath.Join(srcDir, name),
			finalDir:    filepath.Join(dst, base),
		})
	}
	return items, nil
}

func runExtract(cfg config) {
	items, err := scanArchives(cfg.src, cfg.dst)
	if err != nil {
		fatalf("Reading src: %v", err)
	}

	if len(items) == 0 {
		fmt.Println("No archives found under", cfg.src)
		os.Exit(0)
	}

	fmt.Printf("Found %d archive(s) to extract\n\n", len(items))
	fmt.Printf("=== Extracting archives (%d jobs) ===\n\n", cfg.jobs)

	var (
		totalExtracted atomic.Int64
		totalSkipped   atomic.Int64
		totalErrors    atomic.Int64
		printMu        sync.Mutex
	)

	workCh := make(chan extractItem, len(items))
	for _, item := range items {
		workCh <- item
	}
	close(workCh)

	var wg sync.WaitGroup
	for i := 0; i < cfg.jobs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range workCh {
				// Skip if destination folder already exists and --overwrite not set
				if _, err := os.Stat(item.finalDir); err == nil && !cfg.overwrite {
					printMu.Lock()
					fmt.Printf("[SKIP]  Destination exists (use --overwrite to overwrite): %s\n", item.finalDir)
					totalSkipped.Add(1)
					printMu.Unlock()
					continue
				}

				archiveSize := int64(0)
				if info, err := os.Stat(item.archivePath); err == nil {
					archiveSize = info.Size()
				}

				printMu.Lock()
				if cfg.dryRun {
					fmt.Printf("[DRY]   Would extract: %s\n", item.archivePath)
					fmt.Printf("          Archive size: %s\n", humanSize(archiveSize))
					fmt.Printf("          -> %s/\n", item.finalDir)
					totalExtracted.Add(1)
					printMu.Unlock()
					continue
				}
				fmt.Printf("[START] %s (%s)\n", filepath.Base(item.archivePath), humanSize(archiveSize))
				printMu.Unlock()

				// Extract into cfg.dst itself — the archive already contains
				// a top-level folder matching its own basename (e.g.
				// appdata.tar.gz contains an "appdata/" entry), so extracting
				// into dst directly produces dst/appdata/... rather than
				// dst/appdata/appdata/...
				if err := extractArchive(item.archivePath, cfg.dst); err != nil {
					printMu.Lock()
					fmt.Fprintf(os.Stderr, "[ERROR] %s: %v\n", item.archivePath, err)
					totalErrors.Add(1)
					printMu.Unlock()
				} else {
					printMu.Lock()
					fmt.Printf("[DONE]  %s\n", filepath.Base(item.archivePath))
					fmt.Printf("          Archive size: %s\n", humanSize(archiveSize))
					fmt.Printf("          -> %s/\n", item.finalDir)
					totalExtracted.Add(1)
					printMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()

	label := "Extracted"
	if cfg.dryRun {
		label = "Would extract"
	}

	fmt.Println()
	fmt.Println("=========================================")
	fmt.Printf("  %-28s %d\n", label+":", totalExtracted.Load())
	fmt.Printf("  %-28s %d\n", "Skipped (folder exists):", totalSkipped.Load())
	fmt.Printf("  %-28s %d\n", "Errors:", totalErrors.Load())
	fmt.Println("=========================================")
}

// extractArchive extracts a single .tar.gz or .tar.zst archive into dstDir.
// The archive is expected to already contain a top-level folder matching
// its own basename, so dstDir should be the PARENT directory the archive's
// folder should land in (e.g. extracting appdata.tar.gz into dst produces
// dst/appdata/..., not dst/appdata/appdata/...).
// The destination directory is created before extraction.
func extractArchive(archivePath, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return fmt.Errorf("mkdir dst: %w", err)
	}

	if strings.HasSuffix(archivePath, ".tar.zst") {
		// Decompress with zstd piped into tar
		zstdCmd := exec.Command("zstd", "-T0", "-d", archivePath, "--stdout")
		tarCmd := exec.Command("tar",
			"--same-owner", "--numeric-owner",
			"-xpf", "-",
			"--xattrs", "--xattrs-include=*.*", "--acls",
			"-C", dstDir,
		)
		pipe, err := zstdCmd.StdoutPipe()
		if err != nil {
			return fmt.Errorf("pipe: %w", err)
		}
		tarCmd.Stdin = pipe
		zstdCmd.Stderr = os.Stderr
		tarCmd.Stderr = os.Stderr

		if err := zstdCmd.Start(); err != nil {
			return fmt.Errorf("starting zstd: %w", err)
		}
		if err := tarCmd.Start(); err != nil {
			return fmt.Errorf("starting tar: %w", err)
		}
		if err := zstdCmd.Wait(); err != nil {
			return fmt.Errorf("zstd: %w", err)
		}
		return tarCmd.Wait()
	}

	// .tar.gz — tar handles decompression natively
	cmd := exec.Command("tar",
		"--same-owner", "--numeric-owner",
		"-xzpf", archivePath,
		"--xattrs", "--xattrs-include=*.*", "--acls",
		"-C", dstDir,
	)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// ---------------------------------------------------------------------------
// Archive mode
// ---------------------------------------------------------------------------

// buildArchiveWork constructs the flat list of work items to archive,
// given the top-level dirs under src and the active config. Subdir read
// errors are reported via the warn callback (may be nil) and that
// top-level dir is skipped, rather than aborting the whole run.
func buildArchiveWork(cfg config, topDirs []string, warn func(string)) []workItem {
	seen := make(map[string]struct{})
	var work []workItem

	if cfg.subDirs {
		for _, topDir := range topDirs {
			subs, err := subdirs(topDir)
			if err != nil {
				if warn != nil {
					warn(fmt.Sprintf("Reading %s: %v", topDir, err))
				}
				continue
			}
			for _, sub := range subs {
				cleanSub := filepath.Clean(sub)
				if _, already := seen[cleanSub]; already {
					continue
				}
				seen[cleanSub] = struct{}{}
				archiveName := filepath.Base(cleanSub) + archiveExt(cfg.compressor)
				archivePath := filepath.Join(topDir, archiveName)
				work = append(work, workItem{sub: cleanSub, archivePath: archivePath})
			}
		}
	} else {
		for _, topDir := range topDirs {
			cleanTop := filepath.Clean(topDir)
			if _, already := seen[cleanTop]; already {
				continue
			}
			seen[cleanTop] = struct{}{}
			archiveName := filepath.Base(cleanTop) + archiveExt(cfg.compressor)
			// Archives drop directly into the root src dir
			archivePath := filepath.Join(cfg.src, archiveName)
			work = append(work, workItem{sub: cleanTop, archivePath: archivePath})
		}
	}

	return work
}

func runArchive(cfg config) {
	// Collect all top-level dirs
	topDirs, err := subdirs(cfg.src)
	if err != nil {
		fatalf("Reading src: %v", err)
	}
	if len(topDirs) == 0 {
		fmt.Println("No top-level directories found under", cfg.src)
		os.Exit(0)
	}

	work := buildArchiveWork(cfg, topDirs, func(msg string) {
		fmt.Fprintf(os.Stderr, "[ERROR] %s\n", msg)
	})

	if len(work) == 0 {
		fmt.Println("No folders found to archive under", cfg.src)
		os.Exit(0)
	}

	if cfg.subDirs {
		fmt.Printf("Found %d subfolders to process across %d top-level dirs\n\n", len(work), len(topDirs))
	} else {
		fmt.Printf("Found %d top-level folders to process\n\n", len(work))
	}

	// Phase 1: archive folders
	fmt.Printf("=== Phase 1: Archiving folders (%d jobs) ===\n\n", cfg.jobs)

	var (
		totalArchived        atomic.Int64
		totalSkipped         atomic.Int64
		totalErrors          atomic.Int64
		totalBytes           atomic.Int64
		totalCompressedBytes atomic.Int64
		printMu              sync.Mutex
	)

	workCh := make(chan workItem, len(work))
	for _, w := range work {
		workCh <- w
	}
	close(workCh)

	var wg sync.WaitGroup
	for i := 0; i < cfg.jobs; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for item := range workCh {
				// Check skip before doing any expensive work
				if _, err := os.Stat(item.archivePath); err == nil && !cfg.overwrite {
					printMu.Lock()
					fmt.Printf("[SKIP]  Archive exists (use --overwrite to overwrite): %s\n", item.archivePath)
					totalSkipped.Add(1)
					printMu.Unlock()
					continue
				}

				// Calculate size here in the worker, not upfront
				size, err := dirSize(item.sub)
				if err != nil {
					printMu.Lock()
					fmt.Fprintf(os.Stderr, "[ERROR] Size of %s: %v\n", item.sub, err)
					totalErrors.Add(1)
					printMu.Unlock()
					continue
				}
				item.size = size

				// Print immediately — don't wait for archive to finish
				printMu.Lock()
				if cfg.dryRun {
					fmt.Printf("[DRY]   Would archive: %s\n", item.sub)
					fmt.Printf("          Raw size:   %s\n", humanSize(item.size))
					fmt.Printf("          -> %s\n", item.archivePath)
					totalArchived.Add(1)
					totalBytes.Add(item.size)
					printMu.Unlock()
					continue
				}
				fmt.Printf("[START] %s (%s)\n", item.sub, humanSize(item.size))
				printMu.Unlock()

				res := processItem(cfg, item)

				printMu.Lock()
				if res.err != nil {
					fmt.Fprintf(os.Stderr, "[ERROR] %s: %v\n", res.sub, res.err)
					totalErrors.Add(1)
				} else {
					fmt.Printf("[DONE]  %s\n", res.sub)
					fmt.Printf("          Raw size:   %s\n", humanSize(res.rawSize))
					if res.rawSize > 0 {
						ratio := 100.0 - (float64(res.compressed)/float64(res.rawSize))*100.0
						fmt.Printf("          Compressed: %s (%.1f%% smaller)\n", humanSize(res.compressed), ratio)
					} else {
						fmt.Printf("          Compressed: %s\n", humanSize(res.compressed))
					}
					fmt.Printf("          -> %s\n", res.archivePath)
					totalArchived.Add(1)
					totalBytes.Add(res.rawSize)
					totalCompressedBytes.Add(res.compressed)
				}
				printMu.Unlock()
			}
		}()
	}
	wg.Wait()

	// Phase 2: rsync dirs to dst (sequential, after all archiving done)
	fmt.Println()
	fmt.Println("=== Phase 2: Rsyncing to destination ===")
	fmt.Println()

	var rsyncErrors atomic.Int64

	if cfg.subDirs {
		// Sync the top-level directories, matching rel paths
		for _, topDir := range topDirs {
			rel, _ := filepath.Rel(cfg.src, topDir)
			dstDir := filepath.Join(cfg.dst, rel)

			if cfg.dryRun {
				fmt.Printf("[DRY]   Would rsync: %s/\n          -> %s/\n", topDir, dstDir)
				continue
			}

			fmt.Printf("[RSYNC] %s/ -> %s/\n", topDir, dstDir)
			if err := rsync(cfg.compressor, topDir, dstDir, cfg.overwrite); err != nil {
				fmt.Fprintf(os.Stderr, "[ERROR] rsync failed for %s: %v\n", topDir, err)
				rsyncErrors.Add(1)
			}
		}
	} else {
		// Sync the source root directly to the destination root
		if cfg.dryRun {
			fmt.Printf("[DRY]   Would rsync: %s/\n          -> %s/\n", cfg.src, cfg.dst)
		} else {
			fmt.Printf("[RSYNC] %s/ -> %s/\n", cfg.src, cfg.dst)
			if err := rsync(cfg.compressor, cfg.src, cfg.dst, cfg.overwrite); err != nil {
				fmt.Fprintf(os.Stderr, "[ERROR] rsync failed for %s: %v\n", cfg.src, err)
				rsyncErrors.Add(1)
			}
		}
	}

	// Summary
	label := "Archived"
	if cfg.dryRun {
		label = "Would archive"
	}

	rawTotal := totalBytes.Load()
	compTotal := totalCompressedBytes.Load()

	fmt.Println()
	fmt.Println("=========================================")
	fmt.Printf("  %-28s %d\n", label+":", totalArchived.Load())
	fmt.Printf("  %-28s %d\n", "Skipped (archive exists):", totalSkipped.Load())
	fmt.Printf("  %-28s %d\n", "Errors:", totalErrors.Load()+rsyncErrors.Load())
	fmt.Printf("  %-28s %s\n", "Total raw size:", humanSize(rawTotal))
	if !cfg.dryRun && compTotal > 0 && rawTotal > 0 {
		ratio := 100.0 - (float64(compTotal)/float64(rawTotal))*100.0
		fmt.Printf("  %-28s %s (%.1f%% smaller)\n", "Total compressed size:", humanSize(compTotal), ratio)
	}
	fmt.Println("=========================================")
}

// ---------------------------------------------------------------------------
// Shared helpers
// ---------------------------------------------------------------------------

// processItem handles a single folder archive job.
func processItem(cfg config, item workItem) result {
	res := result{sub: item.sub, archivePath: item.archivePath, rawSize: item.size}

	if err := archive(cfg.compressor, cfg.zstdLevel, item.sub, item.archivePath); err != nil {
		res.err = err
		return res
	}

	if info, err := os.Stat(item.archivePath); err == nil {
		res.compressed = info.Size()
	}
	return res
}

// archive compresses a folder into an archive file using the chosen compressor.
func archive(compressor string, zstdLevel int, src, dst string) error {
	srcDir := filepath.Dir(src)
	srcBase := filepath.Base(src)

	switch compressor {
	case "zstd":
		tar := exec.Command("tar",
			"--same-owner", "--numeric-owner",
			"-cpf", "-",
			"--xattrs", "--xattrs-include=*.*", "--acls",
			"-C", srcDir, srcBase,
		)
		zstdCmd := exec.Command("zstd", "-T0", fmt.Sprintf("-%d", zstdLevel), "-o", dst)
		pipe, err := tar.StdoutPipe()
		if err != nil {
			return fmt.Errorf("pipe: %w", err)
		}
		zstdCmd.Stdin = pipe
		tar.Stderr = os.Stderr
		zstdCmd.Stderr = os.Stderr

		if err := zstdCmd.Start(); err != nil {
			return fmt.Errorf("starting zstd: %w", err)
		}
		if err := tar.Run(); err != nil {
			return fmt.Errorf("tar: %w", err)
		}
		return zstdCmd.Wait()

	default: // gzip
		cmd := exec.Command("tar",
			"--same-owner", "--numeric-owner",
			"-czpf", dst,
			"--xattrs", "--xattrs-include=*.*", "--acls",
			"-C", srcDir, srcBase,
		)
		cmd.Stderr = os.Stderr
		return cmd.Run()
	}
}

// rsync creates the destination directory (mirroring the source dir's
// permissions and ownership) and transfers only archive files into it.
// No recursion, no other files — the source folders stay behind.
// If overwrite is false, any archive that already exists at dst is
// excluded from the transfer (and reported) rather than being clobbered.
func rsync(compressor string, src, dst string, overwrite bool) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("stat src: %w", err)
	}
	_, dstErr := os.Stat(dst)
	dstExists := dstErr == nil

	if err := os.MkdirAll(dst, srcInfo.Mode()); err != nil {
		return fmt.Errorf("mkdir dst: %w", err)
	}
	// Mirror ownership only if we just created the directory.
	if !dstExists {
		if stat, ok := srcInfo.Sys().(*syscall.Stat_t); ok {
			if err := os.Lchown(dst, int(stat.Uid), int(stat.Gid)); err != nil {
				return fmt.Errorf("chown dst: %w", err)
			}
		}
	}

	ext := archiveExt(compressor)
	entries, err := os.ReadDir(src)
	if err != nil {
		return fmt.Errorf("reading src: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ext) {
			names = append(names, e.Name())
		}
	}

	if !overwrite {
		var filtered []string
		for _, name := range names {
			if _, err := os.Stat(filepath.Join(dst, name)); err == nil {
				fmt.Printf("[SKIP]  Archive exists at destination (use --overwrite to overwrite): %s\n", filepath.Join(dst, name))
				continue
			}
			filtered = append(filtered, name)
		}
		names = filtered
	}

	if len(names) == 0 {
		// Nothing to transfer (everything skipped or src had no matching archives).
		return nil
	}

	cmd := exec.Command("rsync",
		"--numeric-ids",
		"--no-recursive",
		"--files-from=-",
		strings.TrimRight(src, "/"),
		dst+"/",
	)
	cmd.Stdin = strings.NewReader(strings.Join(names, "\n"))
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// subdirs returns immediate subdirectories of dir.
func subdirs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(dir, e.Name()))
		}
	}
	return dirs, nil
}

// dirSize returns the total size of all files under a directory.
// Errors on individual files are logged and skipped.
func dirSize(path string) (int64, error) {
	var total int64
	err := filepath.Walk(path, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			fmt.Fprintf(os.Stderr, "[WARN]  Skipping %s: %v\n", p, err)
			return nil
		}
		if !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

func archiveExt(compressor string) string {
	if compressor == "zstd" {
		return ".tar.zst"
	}
	return ".tar.gz"
}

func humanSize(b int64) string {
	if b == 0 {
		return "0 B"
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.2f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}

// parseCompressor parses "--c" values: "gzip", "zstd", or "zstd:N" (N = 1-19).
func parseCompressor(s string) (name string, zstdLevel int, err error) {
	switch {
	case s == "gzip":
		return "gzip", 0, nil
	case s == "zstd":
		return "zstd", 3, nil // zstd default level
	case strings.HasPrefix(s, "zstd:"):
		levelStr := strings.TrimPrefix(s, "zstd:")
		level, convErr := strconv.Atoi(levelStr)
		if convErr != nil || level < 1 || level > 19 {
			return "", 0, fmt.Errorf("invalid zstd level %q — must be an integer between 1 and 19", levelStr)
		}
		return "zstd", level, nil
	default:
		return "", 0, fmt.Errorf("--c must be 'gzip', 'zstd', or 'zstd:N' (e.g. zstd:6)")
	}
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "FATAL: "+format+"\n", args...)
	os.Exit(1)
}
