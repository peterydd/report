package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peterydd/report/pkg/config"
)

func TestResolveWorkbookNamePolicies(t *testing.T) {
	now := time.Date(2026, time.December, 7, 13, 14, 15, 123456789, time.UTC)
	dir := t.TempDir()
	base := filepath.Join(dir, "report.xlsx")
	if err := os.WriteFile(base, []byte("old"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	tests := []struct {
		name    string
		policy  config.ExistingFilePolicy
		prefix  string
		want    string
		wantErr bool
	}{
		{
			name:   "overwrite keeps existing name",
			policy: config.ExistingFilePolicyOverwrite,
			prefix: strings.TrimSuffix(base, ".xlsx"),
			want:   base,
		},
		{
			name:    "error rejects existing name",
			policy:  config.ExistingFilePolicyError,
			prefix:  strings.TrimSuffix(base, ".xlsx"),
			wantErr: true,
		},
		{
			name:   "timestamp changes only conflicting name",
			policy: config.ExistingFilePolicyTimestamp,
			prefix: strings.TrimSuffix(base, ".xlsx"),
			want:   filepath.Join(dir, "report_20261207_131415.123456789.xlsx"),
		},
		{
			name:   "timestamp keeps free name",
			policy: config.ExistingFilePolicyTimestamp,
			prefix: filepath.Join(dir, "free"),
			want:   filepath.Join(dir, "free.xlsx"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			workbook := &config.WorkBook{
				Prefix:             tt.prefix,
				Suffix:             ".xlsx",
				ExistingFilePolicy: tt.policy,
			}
			got, err := resolveWorkbookName(workbook, now)
			if (err != nil) != tt.wantErr {
				t.Fatalf("resolveWorkbookName() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Fatalf("resolveWorkbookName() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAppRun_PartialFailurePolicySkip(t *testing.T) {
	resetTestState()
	cfg := sampleConfig()
	cfg.Reports[0].PartialFailurePolicy = config.PartialFailurePolicySkip
	deps, mockDB, mockMail, captured := buildDeps(t)
	mockDB.SetStreamError("SELECT id, name FROM orders", "stream failed")
	mockDB.SetQueryResult("SELECT id, total FROM summary", [][]interface{}{{1, 10}})

	if err := NewAppWithDeps(cfg, deps).Run(); err == nil {
		t.Fatal("Run() error = nil; want partial sheet failure")
	}
	if got := len(*captured); got != 0 {
		t.Fatalf("workbook count = %d; want 0", got)
	}
	if got := mockMail.GetSendCount(); got != 0 {
		t.Fatalf("mail send count = %d; want 0", got)
	}
}

func TestAppRun_ExistingFilePolicyError(t *testing.T) {
	resetTestState()
	dir := t.TempDir()
	base := filepath.Join(dir, "report.xlsx")
	if err := os.WriteFile(base, []byte("old"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg := sampleConfig()
	cfg.Reports[0].WorkBook = &config.WorkBook{
		Prefix:             filepath.Join(dir, "report"),
		Suffix:             ".xlsx",
		ExistingFilePolicy: config.ExistingFilePolicyError,
	}
	deps, mockDB, mockMail, captured := buildDeps(t)
	mockDB.SetStreamResult("SELECT id, name FROM orders", [][]interface{}{{1, "a"}})
	mockDB.SetQueryResult("SELECT id, total FROM summary", [][]interface{}{{1, 10}})

	if err := NewAppWithDeps(cfg, deps).Run(); err == nil {
		t.Fatal("Run() error = nil; want existing workbook error")
	}
	if got := len(*captured); got != 0 {
		t.Fatalf("workbook count = %d; want 0", got)
	}
	if got := mockMail.GetSendCount(); got != 0 {
		t.Fatalf("mail send count = %d; want 0", got)
	}
	contents, err := os.ReadFile(base)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(contents) != "old" {
		t.Fatalf("existing workbook contents = %q, want old", contents)
	}
}

func TestAppRun_ExistingFilePolicyTimestamp(t *testing.T) {
	resetTestState()
	dir := t.TempDir()
	base := filepath.Join(dir, "report.xlsx")
	if err := os.WriteFile(base, []byte("old"), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	cfg := sampleConfig()
	cfg.Reports[0].WorkBook = &config.WorkBook{
		Prefix:             filepath.Join(dir, "report"),
		Suffix:             ".xlsx",
		ExistingFilePolicy: config.ExistingFilePolicyTimestamp,
	}
	deps, mockDB, mockMail, captured := buildDeps(t)
	mockDB.SetStreamResult("SELECT id, name FROM orders", [][]interface{}{{1, "a"}})
	mockDB.SetQueryResult("SELECT id, total FROM summary", [][]interface{}{{1, 10}})

	if err := NewAppWithDeps(cfg, deps).Run(); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if got := len(*captured); got != 1 {
		t.Fatalf("workbook count = %d; want 1", got)
	}
	if (*captured)[0] == base || !strings.HasPrefix((*captured)[0], filepath.Join(dir, "report_")) || filepath.Ext((*captured)[0]) != ".xlsx" {
		t.Fatalf("timestamp workbook name = %q", (*captured)[0])
	}
	if got := mockMail.GetSendCount(); got != 1 {
		t.Fatalf("mail send count = %d; want 1", got)
	}
}
