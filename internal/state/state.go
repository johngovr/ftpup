package state

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const Version = 1

type Status string

const (
	StatusOK            Status = "ok"
	StatusSkippedSame   Status = "skipped_same"
	StatusSkippedExists Status = "skipped_exists"
	StatusOverwritten   Status = "overwritten"
	StatusFailed        Status = "failed"
)

// PendingDelete records a local file awaiting delayed deletion.
type PendingDelete struct {
	Path       string    `json:"path"`
	UploadedAt time.Time `json:"uploaded_at"`
	Attempts   int       `json:"attempts"`
}

// ReportItem is one upload attempt result awaiting a batch e-mail.
type ReportItem struct {
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	Status     Status    `json:"status"`
	RemotePath string    `json:"remote_path"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Attempts   int       `json:"attempts"`
	Error      string    `json:"error,omitempty"`
}

// File is the on-disk state representation (see spec section 7).
type File struct {
	Version       int             `json:"version"`
	BatchSeq      int             `json:"batch_seq"`
	PendingDelete []PendingDelete `json:"pending_delete"`
	PendingReport []ReportItem    `json:"pending_report"`
}

// Store guards a state File with a mutex and persists it atomically.
type Store struct {
	mu       sync.Mutex
	path     string
	data     File
	warnings []string
}

// Load reads the state file. A missing file yields empty state. A corrupt file
// is moved aside and empty state is used; the reason is exposed via Warnings.
func Load(path string) (*Store, error) {
	s := &Store{path: path, data: File{Version: Version}}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("read state file: %w", err)
	}
	var f File
	if err := json.Unmarshal(raw, &f); err != nil {
		backup := fmt.Sprintf("%s.corrupt-%s", path, time.Now().Format("20060102-150405"))
		if rerr := os.Rename(path, backup); rerr != nil {
			s.warnings = append(s.warnings,
				fmt.Sprintf("state file corrupt and could not be backed up: %v", rerr))
		} else {
			s.warnings = append(s.warnings,
				fmt.Sprintf("state file corrupt; backed up to %s", backup))
		}
		return s, nil
	}
	if f.Version == 0 {
		f.Version = Version
	}
	s.data = f
	return s, nil
}

// Warnings returns non-fatal problems encountered while loading.
func (s *Store) Warnings() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.warnings...)
}

func (s *Store) Path() string { return s.path }

// BatchSeq returns the last completed batch number.
func (s *Store) BatchSeq() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data.BatchSeq
}

// Snapshot returns a deep copy of the current state.
func (s *Store) Snapshot() File {
	s.mu.Lock()
	defer s.mu.Unlock()
	return clone(s.data)
}

func (s *Store) AddPendingDelete(path string, uploadedAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.PendingDelete {
		if s.data.PendingDelete[i].Path == path {
			s.data.PendingDelete[i].UploadedAt = uploadedAt
			return
		}
	}
	s.data.PendingDelete = append(s.data.PendingDelete, PendingDelete{Path: path, UploadedAt: uploadedAt})
}

func (s *Store) PendingDeletes() []PendingDelete {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]PendingDelete(nil), s.data.PendingDelete...)
}

func (s *Store) RemovePendingDelete(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.data.PendingDelete[:0]
	for _, p := range s.data.PendingDelete {
		if p.Path != path {
			out = append(out, p)
		}
	}
	s.data.PendingDelete = out
}

func (s *Store) IncrementDeleteAttempts(path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.data.PendingDelete {
		if s.data.PendingDelete[i].Path == path {
			s.data.PendingDelete[i].Attempts++
			return
		}
	}
}

func (s *Store) AddReport(item ReportItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.data.PendingReport = append(s.data.PendingReport, item)
}

func (s *Store) PendingReport() []ReportItem {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]ReportItem(nil), s.data.PendingReport...)
}

// CompleteBatch increments batch_seq and clears pending reports.
func (s *Store) CompleteBatch() {
	s.mu.Lock()
	s.data.BatchSeq++
	s.data.PendingReport = nil
	s.mu.Unlock()
}

// Save atomically writes the state file (tmp -> fsync -> rename).
func (s *Store) Save() error {
	s.mu.Lock()
	data := clone(s.data)
	path := s.path
	s.mu.Unlock()

	if path == "" {
		return nil
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create state directory: %w", err)
		}
	}
	raw, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal state: %w", err)
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create temp state: %w", err)
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("write temp state: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("sync temp state: %w", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("close temp state: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("rename state: %w", err)
	}
	return nil
}

func clone(f File) File {
	out := File{
		Version:       f.Version,
		BatchSeq:      f.BatchSeq,
		PendingDelete: append([]PendingDelete(nil), f.PendingDelete...),
		PendingReport: append([]ReportItem(nil), f.PendingReport...),
	}
	return out
}
