// Package backups reads the backups volume and reports how fresh the newest
// complete backup is.
//
// The backup job (deploy/backup/backup.sh) writes each run into a directory
// named after its UTC start time (20261209T020000Z), first as <name>.partial,
// and renames it only after every file is written and checked, with a MANIFEST
// file last. A directory without a MANIFEST is therefore never counted.
package backups

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// Backup states.
const (
	// StatusOK: the newest complete backup is younger than the maximum age.
	StatusOK = "OK"
	// StatusStale: the newest complete backup is older than the maximum age.
	StatusStale = "STALE"
	// StatusMissing: no complete backup exists yet.
	StatusMissing = "MISSING"
	// StatusUnknown: the volume could not be read.
	StatusUnknown = "UNKNOWN"
)

// Layout is the time layout of a backup directory's name.
const Layout = "20060102T150405Z"

// ManifestName is the file that marks a backup as complete.
const ManifestName = "MANIFEST"

var backupName = regexp.MustCompile(`^\d{8}T\d{6}Z$`)

// Report describes the backups found in the volume.
type Report struct {
	Status string `json:"status"`
	// Latest is the newest complete backup's name; empty when there is none.
	Latest string `json:"latest,omitempty"`
	// LatestAt is when the newest complete backup started.
	LatestAt *time.Time `json:"latest_at,omitempty"`
	// AgeSeconds is how old the newest complete backup is.
	AgeSeconds *int64 `json:"age_seconds,omitempty"`
	// SizeBytes is the size of the newest complete backup.
	SizeBytes int64 `json:"size_bytes"`
	// Count is how many complete backups are kept.
	Count int `json:"count"`
	// MaxAgeSeconds is the age after which the newest backup is stale.
	MaxAgeSeconds int64 `json:"max_age_seconds"`
}

// Scan reads dir and reports its backups as of now.
func Scan(dir string, maxAge time.Duration, now time.Time) Report {
	report := Report{Status: StatusMissing, MaxAgeSeconds: int64(maxAge / time.Second)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return report
		}
		report.Status = StatusUnknown
		return report
	}
	var newest time.Time
	for _, entry := range entries {
		if !entry.IsDir() || !backupName.MatchString(entry.Name()) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, entry.Name(), ManifestName)); err != nil {
			continue
		}
		started, err := time.Parse(Layout, entry.Name())
		if err != nil {
			continue
		}
		report.Count++
		if started.After(newest) {
			newest = started
			report.Latest = entry.Name()
		}
	}
	if report.Count == 0 {
		return report
	}
	at := newest.UTC()
	age := int64(now.Sub(at) / time.Second)
	if age < 0 {
		age = 0
	}
	report.LatestAt = &at
	report.AgeSeconds = &age
	report.SizeBytes = sizeOf(filepath.Join(dir, report.Latest))
	if now.Sub(at) > maxAge {
		report.Status = StatusStale
	} else {
		report.Status = StatusOK
	}
	return report
}

// sizeOf adds up the regular files directly in dir. A file it cannot stat
// counts as zero: the size is informational.
func sizeOf(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}
		if info, err := entry.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}
