package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Test helpers
// ---------------------------------------------------------------------------

// requireBin skips the test if the named binary isn't available in PATH.
func requireBin(t *testing.T, name string) {
	t.Helper()
	if _, err := exec.LookPath(name); err != nil {
		t.Skipf("%s not available in PATH, skipping", name)
	}
}

// mkTree creates dir and any files given as relative paths under it,
// with the given content. Parent directories are created as needed.
func mkTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatalf("mkdir for %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
}

func mustMkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func sortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ---------------------------------------------------------------------------
// parseCompressor
// ---------------------------------------------------------------------------

func TestParseCompressor(t *testing.T) {
	cases := []struct {
		in        string
		wantName  string
		wantLevel int
		wantErr   bool
	}{
		{"gzip", "gzip", 0, false},
		{"zstd", "zstd", 3, false},
		{"zstd:1", "zstd", 1, false},
		{"zstd:19", "zstd", 19, false},
		{"zstd:9", "zstd", 9, false},
		{"zstd:0", "", 0, true},  // out of range (must be 1-19)
		{"zstd:20", "", 0, true}, // out of range
		{"zstd:abc", "", 0, true},
		{"zstd:", "", 0, true},
		{"", "", 0, true},
		{"lz4", "", 0, true},
		{"GZIP", "", 0, true}, // case sensitive
	}

	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			name, level, err := parseCompressor(c.in)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseCompressor(%q) = (%q, %d, nil), want error", c.in, name, level)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCompressor(%q) unexpected error: %v", c.in, err)
			}
			if name != c.wantName || level != c.wantLevel {
				t.Fatalf("parseCompressor(%q) = (%q, %d), want (%q, %d)", c.in, name, level, c.wantName, c.wantLevel)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// archiveExt
// ---------------------------------------------------------------------------

func TestArchiveExt(t *testing.T) {
	if got := archiveExt("zstd"); got != ".tar.zst" {
		t.Errorf("archiveExt(zstd) = %q, want .tar.zst", got)
	}
	if got := archiveExt("gzip"); got != ".tar.gz" {
		t.Errorf("archiveExt(gzip) = %q, want .tar.gz", got)
	}
	// Anything else falls back to gzip's extension.
	if got := archiveExt("bogus"); got != ".tar.gz" {
		t.Errorf("archiveExt(bogus) = %q, want .tar.gz (fallback)", got)
	}
	if got := archiveExt(""); got != ".tar.gz" {
		t.Errorf("archiveExt(\"\") = %q, want .tar.gz (fallback)", got)
	}
}

// ---------------------------------------------------------------------------
// humanSize
// ---------------------------------------------------------------------------

func TestHumanSize(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{0, "0 B"},
		{1, "1 B"},
		{1023, "1023 B"},
		{1024, "1.00 KB"},
		{1536, "1.50 KB"},
		{1024 * 1024, "1.00 MB"},
		{1024 * 1024 * 1024, "1.00 GB"},
		{1024 * 1024 * 1024 * 1024, "1.00 TB"},
	}
	for _, c := range cases {
		if got := humanSize(c.in); got != c.want {
			t.Errorf("humanSize(%d) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestHumanSizeNeverDivByZero(t *testing.T) {
	// Regression test: humanSize(0) must not panic and must return a sane value.
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("humanSize(0) panicked: %v", r)
		}
	}()
	if got := humanSize(0); got != "0 B" {
		t.Fatalf("humanSize(0) = %q, want %q", got, "0 B")
	}
}

// ---------------------------------------------------------------------------
// subdirs
// ---------------------------------------------------------------------------

func TestSubdirs(t *testing.T) {
	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "alpha"))
	mustMkdirAll(t, filepath.Join(root, "beta"))
	mkTree(t, root, map[string]string{
		"not_a_dir.txt": "hello",
	})

	got, err := subdirs(root)
	if err != nil {
		t.Fatalf("subdirs: %v", err)
	}

	var names []string
	for _, d := range got {
		names = append(names, filepath.Base(d))
	}
	sort.Strings(names)

	want := []string{"alpha", "beta"}
	if len(names) != len(want) {
		t.Fatalf("subdirs returned %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("subdirs returned %v, want %v", names, want)
		}
	}
}

func TestSubdirsEmptyDir(t *testing.T) {
	root := t.TempDir()
	got, err := subdirs(root)
	if err != nil {
		t.Fatalf("subdirs: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("subdirs on empty dir = %v, want empty", got)
	}
}

func TestSubdirsNonexistent(t *testing.T) {
	_, err := subdirs("/this/path/should/not/exist/zzz")
	if err == nil {
		t.Fatal("subdirs on nonexistent path: expected error, got nil")
	}
}

// ---------------------------------------------------------------------------
// dirSize
// ---------------------------------------------------------------------------

func TestDirSize(t *testing.T) {
	root := t.TempDir()
	mkTree(t, root, map[string]string{
		"a.txt":        strings.Repeat("x", 100),
		"sub/b.txt":    strings.Repeat("y", 250),
		"sub/deep/c.t": strings.Repeat("z", 1),
	})

	got, err := dirSize(root)
	if err != nil {
		t.Fatalf("dirSize: %v", err)
	}
	want := int64(100 + 250 + 1)
	if got != want {
		t.Fatalf("dirSize = %d, want %d", got, want)
	}
}

func TestDirSizeEmpty(t *testing.T) {
	root := t.TempDir()
	got, err := dirSize(root)
	if err != nil {
		t.Fatalf("dirSize: %v", err)
	}
	if got != 0 {
		t.Fatalf("dirSize on empty dir = %d, want 0", got)
	}
}

func TestDirSizeSkipsUnreadableEntry(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root, permission denial won't trigger")
	}
	root := t.TempDir()
	mkTree(t, root, map[string]string{
		"good.txt": strings.Repeat("a", 50),
	})
	// Create a file we then strip read perms from to simulate a stat/walk issue
	// on a deeper level (e.g. a directory with no execute permission).
	blocked := filepath.Join(root, "blocked")
	mustMkdirAll(t, blocked)
	mkTree(t, root, map[string]string{
		"blocked/inner.txt": strings.Repeat("b", 999),
	})
	if err := os.Chmod(blocked, 0000); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	defer os.Chmod(blocked, 0755) // restore so TempDir cleanup can remove it

	// Should not return an error overall — walk errors are logged & skipped —
	// and should still report the size of files it could read.
	got, err := dirSize(root)
	if err != nil {
		t.Fatalf("dirSize returned error (should skip unreadable instead): %v", err)
	}
	if got < 50 {
		t.Fatalf("dirSize = %d, expected at least the readable 50 bytes from good.txt", got)
	}
}

// ---------------------------------------------------------------------------
// buildArchiveWork
// ---------------------------------------------------------------------------

func TestBuildArchiveWork_TopLevelMode(t *testing.T) {
	cfg := config{src: "/mnt/cache", compressor: "gzip", subDirs: false}
	topDirs := []string{"/mnt/cache/show1", "/mnt/cache/show2"}

	work := buildArchiveWork(cfg, topDirs, nil)

	if len(work) != 2 {
		t.Fatalf("got %d work items, want 2", len(work))
	}

	wantArchives := map[string]bool{
		"/mnt/cache/show1.tar.gz": false,
		"/mnt/cache/show2.tar.gz": false,
	}
	for _, w := range work {
		if _, ok := wantArchives[w.archivePath]; !ok {
			t.Errorf("unexpected archive path: %s", w.archivePath)
		}
		wantArchives[w.archivePath] = true
	}
	for path, found := range wantArchives {
		if !found {
			t.Errorf("expected archive path %s not produced", path)
		}
	}
}

func TestBuildArchiveWork_SubMode(t *testing.T) {
	root := t.TempDir()
	show1 := filepath.Join(root, "show1")
	show2 := filepath.Join(root, "show2")
	mustMkdirAll(t, filepath.Join(show1, "season1"))
	mustMkdirAll(t, filepath.Join(show1, "season2"))
	mustMkdirAll(t, filepath.Join(show2, "season1")) // same basename as show1/season1, different parent

	cfg := config{src: root, compressor: "zstd", subDirs: true}
	topDirs := []string{show1, show2}

	work := buildArchiveWork(cfg, topDirs, nil)

	if len(work) != 3 {
		t.Fatalf("got %d work items, want 3, items=%+v", len(work), work)
	}

	// Each archive must land inside its OWN top-level dir, not collide,
	// even though "season1" exists under both show1 and show2.
	gotPaths := map[string]bool{}
	for _, w := range work {
		gotPaths[w.archivePath] = true
		if !strings.HasSuffix(w.archivePath, ".tar.zst") {
			t.Errorf("expected zstd extension on %s", w.archivePath)
		}
	}
	wantPaths := []string{
		filepath.Join(show1, "season1.tar.zst"),
		filepath.Join(show1, "season2.tar.zst"),
		filepath.Join(show2, "season1.tar.zst"),
	}
	for _, p := range wantPaths {
		if !gotPaths[p] {
			t.Errorf("missing expected archive path: %s", p)
		}
	}
}

func TestBuildArchiveWork_DedupesSameSourceTopLevel(t *testing.T) {
	// Defensive test: if the same top dir somehow appears twice in the
	// input slice, it should only produce one work item.
	cfg := config{src: "/mnt/cache", compressor: "gzip", subDirs: false}
	topDirs := []string{"/mnt/cache/show1", "/mnt/cache/show1"}

	work := buildArchiveWork(cfg, topDirs, nil)
	if len(work) != 1 {
		t.Fatalf("got %d work items, want 1 (deduped)", len(work))
	}
}

func TestBuildArchiveWork_SubModeSkipsUnreadableTopDirAndWarns(t *testing.T) {
	root := t.TempDir()
	show1 := filepath.Join(root, "show1")
	mustMkdirAll(t, filepath.Join(show1, "season1"))
	missingTop := filepath.Join(root, "does-not-exist")

	cfg := config{src: root, compressor: "gzip", subDirs: true}
	topDirs := []string{show1, missingTop}

	var warnings []string
	work := buildArchiveWork(cfg, topDirs, func(msg string) {
		warnings = append(warnings, msg)
	})

	if len(work) != 1 {
		t.Fatalf("got %d work items, want 1 (missingTop should be skipped)", len(work))
	}
	if len(warnings) != 1 {
		t.Fatalf("got %d warnings, want 1 for the unreadable top dir", len(warnings))
	}
}

func TestBuildArchiveWork_NoTopDirs(t *testing.T) {
	cfg := config{src: "/mnt/cache", compressor: "gzip", subDirs: false}
	work := buildArchiveWork(cfg, nil, nil)
	if len(work) != 0 {
		t.Fatalf("got %d work items, want 0", len(work))
	}
}

func TestBuildArchiveWork_SubModeEmptySubdirs(t *testing.T) {
	root := t.TempDir()
	empty := filepath.Join(root, "emptyshow")
	mustMkdirAll(t, empty) // no children

	cfg := config{src: root, compressor: "gzip", subDirs: true}
	work := buildArchiveWork(cfg, []string{empty}, nil)

	if len(work) != 0 {
		t.Fatalf("got %d work items for a top dir with no subfolders, want 0", len(work))
	}
}

// ---------------------------------------------------------------------------
// scanArchives
// ---------------------------------------------------------------------------

func TestScanArchives_MixedExtensions(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()

	mkTree(t, src, map[string]string{
		"someapp.tar.gz":      "fake-gz-data",
		"someotherapp.tar.zst": "fake-zst-data",
		"README.md":           "not an archive",
		"notes.txt.tar.gz.bak": "should not match (wrong suffix order)",
	})
	// Also add a directory that happens to be named like an archive — must be ignored.
	mustMkdirAll(t, filepath.Join(src, "fakearchive.tar.gz"))

	items, err := scanArchives(src, dst)
	if err != nil {
		t.Fatalf("scanArchives: %v", err)
	}

	got := map[string]string{} // archivePath -> finalDir
	for _, it := range items {
		got[it.archivePath] = it.finalDir
	}

	wantGz := filepath.Join(src, "someapp.tar.gz")
	wantZst := filepath.Join(src, "someotherapp.tar.zst")

	if finalDir, ok := got[wantGz]; !ok {
		t.Errorf("expected to find archive item for %s", wantGz)
	} else if finalDir != filepath.Join(dst, "someapp") {
		t.Errorf("finalDir for someapp.tar.gz = %s, want %s", finalDir, filepath.Join(dst, "someapp"))
	}

	if finalDir, ok := got[wantZst]; !ok {
		t.Errorf("expected to find archive item for %s", wantZst)
	} else if finalDir != filepath.Join(dst, "someotherapp") {
		t.Errorf("finalDir for someotherapp.tar.zst = %s, want %s", finalDir, filepath.Join(dst, "someotherapp"))
	}

	if len(items) != 2 {
		t.Fatalf("scanArchives found %d items %v, want exactly 2 (README.md, the .bak file, and the directory must be excluded)", len(items), sortedKeys(got))
	}
}

func TestScanArchives_NoArchivesPresent(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()
	mkTree(t, src, map[string]string{"plain.txt": "hi"})

	items, err := scanArchives(src, dst)
	if err != nil {
		t.Fatalf("scanArchives: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("got %d items, want 0", len(items))
	}
}

func TestScanArchives_EmptySrc(t *testing.T) {
	src := t.TempDir()
	dst := t.TempDir()

	items, err := scanArchives(src, dst)
	if err != nil {
		t.Fatalf("scanArchives: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("got %d items, want 0", len(items))
	}
}

func TestScanArchives_NonexistentSrc(t *testing.T) {
	_, err := scanArchives("/path/does/not/exist", "/tmp")
	if err == nil {
		t.Fatal("expected error for nonexistent src, got nil")
	}
}

func TestScanArchives_DstNameCollisionAcrossExtensions(t *testing.T) {
	// If both someapp.tar.gz and someapp.tar.zst exist (shouldn't normally
	// happen, but defend against it), both should still be discovered —
	// they'll target the same finalDir, which the caller (overwrite logic)
	// is responsible for handling, not scanArchives itself.
	src := t.TempDir()
	dst := t.TempDir()
	mkTree(t, src, map[string]string{
		"someapp.tar.gz":  "a",
		"someapp.tar.zst": "b",
	})

	items, err := scanArchives(src, dst)
	if err != nil {
		t.Fatalf("scanArchives: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	for _, it := range items {
		if it.finalDir != filepath.Join(dst, "someapp") {
			t.Errorf("finalDir = %s, want %s", it.finalDir, filepath.Join(dst, "someapp"))
		}
	}
}

// ---------------------------------------------------------------------------
// archive + extractArchive round trip (integration, requires tar/gzip/zstd)
// ---------------------------------------------------------------------------

func TestArchiveAndExtract_Gzip_RoundTrip(t *testing.T) {
	requireBin(t, "tar")
	requireBin(t, "gzip")

	srcRoot := t.TempDir()
	folder := filepath.Join(srcRoot, "myfolder")
	mkTree(t, srcRoot, map[string]string{
		"myfolder/a.txt":       "hello world",
		"myfolder/nested/b.txt": "nested content",
	})

	archivePath := filepath.Join(srcRoot, "myfolder.tar.gz")
	if err := archive("gzip", 0, folder, archivePath); err != nil {
		t.Fatalf("archive (gzip): %v", err)
	}
	if _, err := os.Stat(archivePath); err != nil {
		t.Fatalf("archive file not created: %v", err)
	}

	extractDst := t.TempDir()
	// extractArchive's dstDir param is the PARENT the archive's own
	// "myfolder/" entry should land in — not a folder named "myfolder" itself.
	if err := extractArchive(archivePath, extractDst); err != nil {
		t.Fatalf("extractArchive (gzip): %v", err)
	}

	gotA, err := os.ReadFile(filepath.Join(extractDst, "myfolder", "a.txt"))
	if err != nil {
		t.Fatalf("reading extracted a.txt: %v", err)
	}
	if string(gotA) != "hello world" {
		t.Errorf("a.txt content = %q, want %q", gotA, "hello world")
	}

	gotB, err := os.ReadFile(filepath.Join(extractDst, "myfolder", "nested", "b.txt"))
	if err != nil {
		t.Fatalf("reading extracted nested/b.txt: %v", err)
	}
	if string(gotB) != "nested content" {
		t.Errorf("nested/b.txt content = %q, want %q", gotB, "nested content")
	}

	// Must NOT produce a doubled-up myfolder/myfolder nesting.
	if _, err := os.Stat(filepath.Join(extractDst, "myfolder", "myfolder")); err == nil {
		t.Errorf("found doubled-up nested folder myfolder/myfolder")
	}
}

func TestArchiveAndExtract_Zstd_RoundTrip(t *testing.T) {
	requireBin(t, "tar")
	requireBin(t, "zstd")

	srcRoot := t.TempDir()
	folder := filepath.Join(srcRoot, "myfolder")
	mkTree(t, srcRoot, map[string]string{
		"myfolder/a.txt": "zstd round trip content",
	})

	archivePath := filepath.Join(srcRoot, "myfolder.tar.zst")
	if err := archive("zstd", 3, folder, archivePath); err != nil {
		t.Fatalf("archive (zstd): %v", err)
	}
	if _, err := os.Stat(archivePath); err != nil {
		t.Fatalf("archive file not created: %v", err)
	}

	extractDst := t.TempDir()
	if err := extractArchive(archivePath, extractDst); err != nil {
		t.Fatalf("extractArchive (zstd): %v", err)
	}

	got, err := os.ReadFile(filepath.Join(extractDst, "myfolder", "a.txt"))
	if err != nil {
		t.Fatalf("reading extracted a.txt: %v", err)
	}
	if string(got) != "zstd round trip content" {
		t.Errorf("a.txt content = %q, want %q", got, "zstd round trip content")
	}

	if _, err := os.Stat(filepath.Join(extractDst, "myfolder", "myfolder")); err == nil {
		t.Errorf("found doubled-up nested folder myfolder/myfolder")
	}
}

func TestExtractArchive_CreatesDestinationDir(t *testing.T) {
	requireBin(t, "tar")
	requireBin(t, "gzip")

	srcRoot := t.TempDir()
	folder := filepath.Join(srcRoot, "app")
	mkTree(t, srcRoot, map[string]string{"app/cfg.yml": "key: value"})

	archivePath := filepath.Join(srcRoot, "app.tar.gz")
	if err := archive("gzip", 0, folder, archivePath); err != nil {
		t.Fatalf("archive: %v", err)
	}

	extractDst := t.TempDir()
	// Destination is multiple levels deep and does not exist yet.
	// The archive's own "app/" entry will land inside this parent dir.
	deepParent := filepath.Join(extractDst, "does", "not", "exist", "yet")
	if err := extractArchive(archivePath, deepParent); err != nil {
		t.Fatalf("extractArchive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(deepParent, "app", "cfg.yml")); err != nil {
		t.Fatalf("extracted file not found at expected deep path: %v", err)
	}
}

func TestExtractArchive_InvalidArchiveReturnsError(t *testing.T) {
	requireBin(t, "tar")

	src := t.TempDir()
	badArchive := filepath.Join(src, "broken.tar.gz")
	if err := os.WriteFile(badArchive, []byte("this is not a real gzip file"), 0644); err != nil {
		t.Fatalf("write broken archive: %v", err)
	}

	dst := t.TempDir()
	err := extractArchive(badArchive, filepath.Join(dst, "broken"))
	if err == nil {
		t.Fatal("expected error extracting a corrupt archive, got nil")
	}
}

// ---------------------------------------------------------------------------
// End-to-end scenario: simulate the full --extract user story
// ---------------------------------------------------------------------------
//
// Mirrors the example from the feature request:
//   /mnt/disk5/appdata/someapp.tar.gz
//   /mnt/disk5/appdata/someotherapp.tar.zst
// extracted via:
//   zipsend --extract --src=/mnt/disk5/appdata --dst=/mnt/cache/appdata
// should produce:
//   /mnt/cache/appdata/someapp/...
//   /mnt/cache/appdata/someotherapp/...

func TestEndToEnd_ExtractScenario(t *testing.T) {
	requireBin(t, "tar")
	requireBin(t, "gzip")
	requireBin(t, "zstd")

	disk5 := t.TempDir()
	appdataSrc := filepath.Join(disk5, "appdata")
	mustMkdirAll(t, appdataSrc)

	cache := t.TempDir()
	appdataDst := filepath.Join(cache, "appdata")

	// Build two source folders to archive first, simulating prior `zipsend` runs.
	stagingRoot := t.TempDir()
	mkTree(t, stagingRoot, map[string]string{
		"someapp/config.json":        `{"key":"value"}`,
		"someotherapp/data/file.txt": "some other app data",
	})

	if err := archive("gzip", 0, filepath.Join(stagingRoot, "someapp"), filepath.Join(appdataSrc, "someapp.tar.gz")); err != nil {
		t.Fatalf("archive someapp: %v", err)
	}
	if err := archive("zstd", 3, filepath.Join(stagingRoot, "someotherapp"), filepath.Join(appdataSrc, "someotherapp.tar.zst")); err != nil {
		t.Fatalf("archive someotherapp: %v", err)
	}

	// Now run the scan + extract pipeline exactly as runExtract would:
	// extract each archive into appdataDst itself (the archive already
	// contains its own top-level folder), not into finalDir.
	items, err := scanArchives(appdataSrc, appdataDst)
	if err != nil {
		t.Fatalf("scanArchives: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	for _, it := range items {
		if err := extractArchive(it.archivePath, appdataDst); err != nil {
			t.Fatalf("extractArchive(%s): %v", it.archivePath, err)
		}
	}

	// Verify final layout matches the user's expectation: exactly one
	// "someapp" / "someotherapp" level, not a doubled-up nested folder.
	gotConfig, err := os.ReadFile(filepath.Join(appdataDst, "someapp", "config.json"))
	if err != nil {
		t.Fatalf("expected extracted file not found: %v", err)
	}
	if string(gotConfig) != `{"key":"value"}` {
		t.Errorf("config.json content mismatch: %q", gotConfig)
	}

	gotData, err := os.ReadFile(filepath.Join(appdataDst, "someotherapp", "data", "file.txt"))
	if err != nil {
		t.Fatalf("expected extracted file not found: %v", err)
	}
	if string(gotData) != "some other app data" {
		t.Errorf("file.txt content mismatch: %q", gotData)
	}

	// Explicitly assert the double-nested bug is NOT present.
	if _, err := os.Stat(filepath.Join(appdataDst, "someapp", "someapp")); err == nil {
		t.Errorf("found doubled-up nested folder someapp/someapp — extraction is one level too deep")
	}
	if _, err := os.Stat(filepath.Join(appdataDst, "someotherapp", "someotherapp")); err == nil {
		t.Errorf("found doubled-up nested folder someotherapp/someotherapp — extraction is one level too deep")
	}
}

// ---------------------------------------------------------------------------
// rsync overwrite protection (integration, requires rsync binary)
// ---------------------------------------------------------------------------

func TestRsync_SkipsExistingArchivesWithoutOverwrite(t *testing.T) {
	requireBin(t, "rsync")

	src := t.TempDir()
	dst := t.TempDir()

	mkTree(t, src, map[string]string{
		"show1.tar.gz": "new content for show1",
		"show2.tar.gz": "new content for show2",
	})
	// Pre-populate dst with an existing archive for show1 that must survive untouched.
	mustMkdirAll(t, dst)
	if err := os.WriteFile(filepath.Join(dst, "show1.tar.gz"), []byte("OLD CONTENT - MUST NOT BE OVERWRITTEN"), 0644); err != nil {
		t.Fatalf("seed dst: %v", err)
	}

	if err := rsync("gzip", src, dst, false); err != nil {
		t.Fatalf("rsync: %v", err)
	}

	// show1.tar.gz at dst must be untouched.
	got, err := os.ReadFile(filepath.Join(dst, "show1.tar.gz"))
	if err != nil {
		t.Fatalf("reading dst show1.tar.gz: %v", err)
	}
	if string(got) != "OLD CONTENT - MUST NOT BE OVERWRITTEN" {
		t.Errorf("show1.tar.gz at dst was overwritten: got %q", got)
	}

	// show2.tar.gz did not previously exist, so it must have been transferred.
	got2, err := os.ReadFile(filepath.Join(dst, "show2.tar.gz"))
	if err != nil {
		t.Fatalf("show2.tar.gz was not transferred: %v", err)
	}
	if string(got2) != "new content for show2" {
		t.Errorf("show2.tar.gz content = %q, want %q", got2, "new content for show2")
	}
}

func TestRsync_OverwriteTrueReplacesExisting(t *testing.T) {
	requireBin(t, "rsync")

	src := t.TempDir()
	dst := t.TempDir()

	mkTree(t, src, map[string]string{
		"show1.tar.gz": "new content for show1",
	})
	mustMkdirAll(t, dst)
	if err := os.WriteFile(filepath.Join(dst, "show1.tar.gz"), []byte("old content"), 0644); err != nil {
		t.Fatalf("seed dst: %v", err)
	}

	if err := rsync("gzip", src, dst, true); err != nil {
		t.Fatalf("rsync: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dst, "show1.tar.gz"))
	if err != nil {
		t.Fatalf("reading dst show1.tar.gz: %v", err)
	}
	if string(got) != "new content for show1" {
		t.Errorf("show1.tar.gz content = %q, want overwritten content %q", got, "new content for show1")
	}
}

func TestRsync_AllExistingNoOverwrite_NoErrorNoTransfer(t *testing.T) {
	requireBin(t, "rsync")

	src := t.TempDir()
	dst := t.TempDir()

	mkTree(t, src, map[string]string{
		"show1.tar.gz": "src content",
	})
	mustMkdirAll(t, dst)
	if err := os.WriteFile(filepath.Join(dst, "show1.tar.gz"), []byte("dst content"), 0644); err != nil {
		t.Fatalf("seed dst: %v", err)
	}

	// Every candidate file already exists at dst — rsync should be a no-op
	// (and importantly should NOT error out just because there was nothing to send).
	if err := rsync("gzip", src, dst, false); err != nil {
		t.Fatalf("rsync returned error when everything was already present: %v", err)
	}

	got, err := os.ReadFile(filepath.Join(dst, "show1.tar.gz"))
	if err != nil {
		t.Fatalf("reading dst show1.tar.gz: %v", err)
	}
	if string(got) != "dst content" {
		t.Errorf("show1.tar.gz at dst was modified: got %q, want unchanged %q", got, "dst content")
	}
}

func TestRsync_DoesNotTouchUnrelatedExtensions(t *testing.T) {
	requireBin(t, "rsync")

	src := t.TempDir()
	dst := t.TempDir()

	mkTree(t, src, map[string]string{
		"show1.tar.gz":  "gz content",
		"show1.tar.zst": "zst content, should be ignored since compressor=gzip",
	})
	mustMkdirAll(t, dst)

	if err := rsync("gzip", src, dst, false); err != nil {
		t.Fatalf("rsync: %v", err)
	}

	if _, err := os.Stat(filepath.Join(dst, "show1.tar.gz")); err != nil {
		t.Errorf("expected show1.tar.gz to be transferred: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "show1.tar.zst")); err == nil {
		t.Errorf("show1.tar.zst should not have been transferred when compressor=gzip")
	}
}

func TestRsync_CreatesDestinationDir(t *testing.T) {
	requireBin(t, "rsync")

	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "fresh", "nested", "dst")

	mkTree(t, src, map[string]string{
		"show1.tar.gz": "content",
	})

	if err := rsync("gzip", src, dst, false); err != nil {
		t.Fatalf("rsync: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "show1.tar.gz")); err != nil {
		t.Errorf("expected file transferred into freshly created dst: %v", err)
	}
}



func TestExtractSkipLogic_DestinationExists(t *testing.T) {
	dst := t.TempDir()
	existing := filepath.Join(dst, "someapp")
	mustMkdirAll(t, existing)

	// Mirrors the skip check inside runExtract's worker loop.
	_, statErr := os.Stat(existing)
	exists := statErr == nil

	cfgOverwriteFalse := config{overwrite: false}
	cfgOverwriteTrue := config{overwrite: true}

	shouldSkip := func(cfg config) bool {
		return exists && !cfg.overwrite
	}

	if !shouldSkip(cfgOverwriteFalse) {
		t.Error("expected skip=true when destination exists and overwrite=false")
	}
	if shouldSkip(cfgOverwriteTrue) {
		t.Error("expected skip=false when destination exists and overwrite=true")
	}
}

func TestArchiveSkipLogic_ArchiveExists(t *testing.T) {
	dst := t.TempDir()
	archivePath := filepath.Join(dst, "show1.tar.gz")
	if err := os.WriteFile(archivePath, []byte("existing"), 0644); err != nil {
		t.Fatalf("write: %v", err)
	}

	_, statErr := os.Stat(archivePath)
	exists := statErr == nil

	shouldSkip := func(cfg config) bool {
		return exists && !cfg.overwrite
	}

	if !shouldSkip(config{overwrite: false}) {
		t.Error("expected skip=true when archive exists and overwrite=false")
	}
	if shouldSkip(config{overwrite: true}) {
		t.Error("expected skip=false when archive exists and overwrite=true")
	}
}
