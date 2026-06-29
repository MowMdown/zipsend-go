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
	noPreserve bool
	dryRun     bool
	jobs       int
	subDirs    bool
}

type workItem struct {
	sub         string
	archivePath string
	size        int64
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
	noPreserve := flag.Bool("no-preserve", false, "Overwrite existing archives (default: skip)")
	dryRun := flag.Bool("dry-run", false, "Preview actions without doing anything")
	jobs := flag.Int("jobs", 1, "Number of parallel archive jobs (default: 1)")
	subDirs := flag.Bool("sub", false, "Archive subfolders one level deep instead of top-level folders")

	flag.Usage = func() {
		fmt.Print(`
zipsend — archive folders and rsync them to a destination

USAGE:
zipsend --src=<path> --dst=<path> [options]

REQUIRED:
--src=<path>       Source root directory (e.g. /mnt/cache)
                   Top-level dirs will be individually archived.

--dst=<path>       Destination root directory (e.g. /mnt/disk5)
                   Archives are rsynced here after creation.

OPTIONS:
--sub              Change behavior to archive subfolders one level deep
                   under each top-level directory instead of the top-level
                   directories themselves.

--c=<compressor>   Compressor to use. One of:
                     gzip        standard gzip (default)
                     zstd        zstd at default level 3
                     zstd:N      zstd at level N, where N is 1-19
                                 1  = fastest, least compression
                                 3  = default balance
                                 9  = good compression
                                 19 = maximum compression, slowest
--jobs=N           Number of folders to archive in parallel (default: 1)
                   Each job runs its own archive process.

--no-preserve      Overwrite existing archives. Without this flag,
                   any folder that already has an archive is skipped.

--dry-run          Preview what would be archived and rsynced.
                   No files are created or transferred.

--help             Show this help message.

EXAMPLES:
# Archive top-level dirs in cache to disk5 using zstd
zipsend --src=/mnt/cache --dst=/mnt/disk5 --c=zstd:9 --jobs=4

# Archive SUB-folders one level deep instead of top-level dirs
zipsend --src=/mnt/cache --dst=/mnt/disk5 --sub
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

	// Parse --c flag: "gzip", "zstd", or "zstd:N" (N = 1-19)
	compName, zstdLevel, err := parseCompressor(*comp)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}

	if *jobs < 1 {
		fmt.Fprintln(os.Stderr, "Error: --jobs must be >= 1")
		os.Exit(1)
	}

	cfg := config{
		src:        filepath.Clean(*src),
		dst:        filepath.Clean(*dst),
		compressor: compName,
		zstdLevel:  zstdLevel,
		noPreserve: *noPreserve,
		dryRun:     *dryRun,
		jobs:       *jobs,
		subDirs:    *subDirs,
	}

	if cfg.dryRun {
		fmt.Println("=== DRY RUN — no files will be created or transferred ===")
		fmt.Println()
	}

	// Collect all top-level dirs
	topDirs, err := subdirs(cfg.src)
	if err != nil {
		fatalf("Reading src: %v", err)
	}
	if len(topDirs) == 0 {
		fmt.Println("No top-level directories found under", cfg.src)
		os.Exit(0)
	}

	// Build a flat list of work items
	seen := make(map[string]struct{})
	var work []workItem

	if cfg.subDirs {
		for _, topDir := range topDirs {
			subs, err := subdirs(topDir)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[ERROR] Reading %s: %v\n", topDir, err)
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
				if _, err := os.Stat(item.archivePath); err == nil && !cfg.noPreserve {
					printMu.Lock()
					fmt.Printf("[SKIP]  Archive exists (use --no-preserve to overwrite): %s\n", item.archivePath)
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
					ratio := 100.0 - (float64(res.compressed)/float64(res.rawSize))*100.0
					fmt.Printf("[DONE]  %s\n", res.sub)
					fmt.Printf("          Raw size:   %s\n", humanSize(res.rawSize))
					fmt.Printf("          Compressed: %s (%.1f%% smaller)\n", humanSize(res.compressed), ratio)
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

	var rsyncErrors int64

	if cfg.subDirs {
		// Old behavior: sync the top-level directories, matching rel paths
		for _, topDir := range topDirs {
			rel, _ := filepath.Rel(cfg.src, topDir)
			dstDir := filepath.Join(cfg.dst, rel)

			if cfg.dryRun {
				fmt.Printf("[DRY]   Would rsync: %s/\n          -> %s/\n", topDir, dstDir)
				continue
			}

			fmt.Printf("[RSYNC] %s/ -> %s/\n", topDir, dstDir)
			if err := rsync(cfg.compressor, topDir, dstDir); err != nil {
				fmt.Fprintf(os.Stderr, "[ERROR] rsync failed for %s: %v\n", topDir, err)
				rsyncErrors++
			}
		}
	} else {
		// New Default: Sync the source root directly to the destination root
		if cfg.dryRun {
			fmt.Printf("[DRY]   Would rsync: %s/\n          -> %s/\n", cfg.src, cfg.dst)
		} else {
			fmt.Printf("[RSYNC] %s/ -> %s/\n", cfg.src, cfg.dst)
			if err := rsync(cfg.compressor, cfg.src, cfg.dst); err != nil {
				fmt.Fprintf(os.Stderr, "[ERROR] rsync failed for %s: %v\n", cfg.src, err)
				rsyncErrors++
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
	fmt.Printf("  %-28s %d\n", "Errors:", totalErrors.Load()+rsyncErrors)
	fmt.Printf("  %-28s %s\n", "Total raw size:", humanSize(rawTotal))
	if !cfg.dryRun && compTotal > 0 {
		ratio := 100.0 - (float64(compTotal)/float64(rawTotal))*100.0
		fmt.Printf("  %-28s %s (%.1f%% smaller)\n", "Total compressed size:", humanSize(compTotal), ratio)
	}
	fmt.Println("=========================================")
}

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
		zstdCmd := exec.Command("zstd", "-T1", fmt.Sprintf("-%d", zstdLevel), "-o", dst)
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
func rsync(compressor string, src, dst string) error {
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
func dirSize(path string) (int64, error) {
	var total int64
	err := filepath.Walk(path, func(_ string, info os.FileInfo, err error) error {
		if err != nil {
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
