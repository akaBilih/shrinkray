package ffmpeg

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFiles(t *testing.T, files map[string]string) {
	t.Helper()
	for path, content := range files {
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
}

func assertContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("%s is gone: %v", filepath.Base(path), err)
	} else if string(got) != want {
		t.Errorf("%s: got %q, want %q", filepath.Base(path), got, want)
	}
}

// If the output cannot be put in place, the original must stay untouched.
// A missing temp file stands in for any failed copy (full disk, lost mount).
func TestFinalizeFailureKeepsOriginal(t *testing.T) {
	for _, name := range []string{"video.mkv", "video.mp4"} {
		for _, replace := range []bool{true, false} {
			dir := t.TempDir()
			original := filepath.Join(dir, name)
			writeFiles(t, map[string]string{original: "original"})

			if _, err := FinalizeTranscode(original, filepath.Join(dir, "missing"), replace); err == nil {
				t.Fatalf("%s replace=%v: expected an error", name, replace)
			}
			assertContent(t, original, "original")
			if entries, _ := os.ReadDir(dir); len(entries) != 1 {
				t.Errorf("%s replace=%v: leftovers: %v", name, replace, entries)
			}
		}
	}
}

// Another file that already has the output name, or an earlier .old backup,
// must never be overwritten.
func TestFinalizeDoesNotOverwriteOtherFiles(t *testing.T) {
	cases := []struct {
		original, bystander string
		replace             bool
	}{
		{"video.mp4", "video.mkv", true},
		{"video.mp4", "video.mkv", false},
		{"video.mkv", "video.mkv.old", false},
	}
	for _, c := range cases {
		dir := t.TempDir()
		original := filepath.Join(dir, c.original)
		bystander := filepath.Join(dir, c.bystander)
		temp := filepath.Join(dir, "video.shrinkray.tmp.mkv")
		writeFiles(t, map[string]string{original: "original", bystander: "keep me", temp: "new"})

		if _, err := FinalizeTranscode(original, temp, c.replace); err == nil {
			t.Errorf("%s with %s present, replace=%v: expected an error", c.original, c.bystander, c.replace)
		}
		assertContent(t, original, "original")
		assertContent(t, bystander, "keep me")
	}
}

// Sonarr and Radarr hardlink downloads into the library. Finalizing must leave
// the torrent client's copy untouched so it can keep seeding. That also means
// the old data stays on disk until the torrent is removed.
func TestFinalizeLeavesHardlinkedCopyIntact(t *testing.T) {
	for _, name := range []string{"video.mkv", "video.mp4"} {
		for _, replace := range []bool{true, false} {
			dir := t.TempDir()
			original := filepath.Join(dir, name)
			seeding := filepath.Join(dir, "torrent-copy")
			temp := filepath.Join(dir, "video.shrinkray.tmp.mkv")
			writeFiles(t, map[string]string{original: "original", temp: "new"})
			if err := os.Link(original, seeding); err != nil {
				t.Skipf("hardlinks not supported: %v", err)
			}

			final, err := FinalizeTranscode(original, temp, replace)
			if err != nil {
				t.Fatalf("%s replace=%v: %v", name, replace, err)
			}
			assertContent(t, final, "new")
			assertContent(t, seeding, "original")
		}
	}
}
