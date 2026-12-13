package jobs

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// RetainedOriginal is a .old backup that Shrinkray itself created.
type RetainedOriginal struct {
	Path    string    `json:"path"`
	Output  string    `json:"output"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"mod_time"`
	KeptAt  time.Time `json:"kept_at"`
}

// RetentionLedger records kept originals. Only files listed here are ever
// deleted, so other .old files in the library are left alone.
type RetentionLedger struct {
	mu      sync.Mutex
	path    string // empty means in memory only
	entries []RetainedOriginal
}

func newRetentionLedger(path string) *RetentionLedger {
	l := &RetentionLedger{path: path}
	if path == "" {
		return l
	}
	data, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(data, &l.entries)
	}
	if err != nil && !os.IsNotExist(err) {
		log.Printf("[retention] Ignoring unreadable ledger %s: %v", path, err)
		l.path = "" // do not overwrite it
	}
	return l
}

// Add records the backup left behind for a finished transcode.
func (l *RetentionLedger) Add(oldPath, output string, now time.Time) {
	info, err := os.Stat(oldPath)
	if err != nil {
		log.Printf("[retention] Cannot record %s: %v", oldPath, err)
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries = append(l.entries, RetainedOriginal{
		Path: oldPath, Output: output, Size: info.Size(), ModTime: info.ModTime(), KeptAt: now,
	})
	l.save()
}

// Sweep deletes backups older than maxAge. A backup is left alone if it changed
// since it was recorded or if the transcoded file that replaced it is missing.
func (l *RetentionLedger) Sweep(maxAge time.Duration, now time.Time) {
	if maxAge <= 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	kept := l.entries[:0]
	for _, e := range l.entries {
		info, err := os.Stat(e.Path)
		if os.IsNotExist(err) {
			// Forget it if someone removed it. Keep it if the whole folder is
			// gone, which usually means an unmounted drive.
			if _, dirErr := os.Stat(filepath.Dir(e.Path)); dirErr == nil {
				continue
			}
		}
		if err != nil || now.Sub(e.KeptAt) < maxAge {
			kept = append(kept, e)
			continue
		}
		if info.Size() != e.Size || !info.ModTime().Equal(e.ModTime) {
			log.Printf("[retention] %s changed since it was kept, not deleting it", e.Path)
			continue
		}
		if out, err := os.Stat(e.Output); err != nil || out.Size() == 0 {
			kept = append(kept, e)
			continue
		}
		if err := os.Remove(e.Path); err != nil {
			log.Printf("[retention] Failed to delete %s: %v", e.Path, err)
			kept = append(kept, e)
			continue
		}
		log.Printf("[retention] Deleted original %s after %s", e.Path, maxAge)
	}
	l.entries = kept
	l.save()
}

// Totals returns how many backups are being kept and the space they use.
func (l *RetentionLedger) Totals() (count int, bytes int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, e := range l.entries {
		bytes += e.Size
	}
	return len(l.entries), bytes
}

// save must be called with l.mu held.
func (l *RetentionLedger) save() {
	if l.path == "" {
		return
	}
	data, err := json.MarshalIndent(l.entries, "", "  ")
	if err == nil {
		tmp := l.path + ".tmp"
		if err = os.WriteFile(tmp, data, 0644); err == nil {
			err = os.Rename(tmp, l.path)
		}
	}
	if err != nil {
		log.Printf("[retention] Failed to save ledger: %v", err)
	}
}

// sweepLoop applies the retention setting now and then every hour.
func sweepLoop(ctx context.Context, ledger *RetentionLedger, days func() int) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		ledger.Sweep(time.Duration(days())*24*time.Hour, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
