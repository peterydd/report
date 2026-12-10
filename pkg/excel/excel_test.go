package excel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/xuri/excelize/v2"
)

func TestSpreadSheet(t *testing.T) {
	data1 := make([][]interface{}, 0)
	data1 = append(data1, []interface{}{"bundle_001", 100.01, 200.01, 21, 1024.01})
	data1 = append(data1, []interface{}{"bundle_002", 100.02, 200.02, 22, 1024.02})
	data1 = append(data1, []interface{}{"bundle_003", 100.03, 200.03, 23, 1024.03})
	data1 = append(data1, []interface{}{"bundle_004", 100.04, 200.04, 24, 1024.04})

	data2 := make([][]interface{}, 0)
	data2 = append(data2, []interface{}{"bundle_005", 100.05, 200.05, 25, 1024.05})
	data2 = append(data2, []interface{}{"bundle_006", 100.06, 200.06, 26, 1024.06})
	data2 = append(data2, []interface{}{"bundle_007", 100.07, 200.07, 27, 1024.07})
	data2 = append(data2, []interface{}{"bundle_008", 100.08, 200.08, 28, 1024.08})

	sts := []*Sheet{
		{
			name:   "sheet页1",
			sql:    "select col1,col2,col3,col4,col5 from table1",
			column: "字段1,字段2,字段3,字段4,字段5",
			data:   data1,
		},
		{
			name:   "sheet页2",
			sql:    "select col1,col2,col3,col4,col5 from table2",
			column: "字段1,字段2,字段3,字段4,字段5",
			data:   data2,
		},
	}

	output := filepath.Join(t.TempDir(), "test.xlsx")
	sp := NewSpreadSheet(output, sts)
	if err := sp.Create(); err != nil {
		t.Fatalf("Create() returned error: %v", err)
	}
	book, err := excelize.OpenFile(output)
	if err != nil {
		t.Fatalf("generated workbook cannot be opened: %v", err)
	}
	if err := book.Close(); err != nil {
		t.Fatalf("Close() returned error: %v", err)
	}
}

func TestSpreadSheet_NonStreamTotalFormulas(t *testing.T) {
	output := filepath.Join(t.TempDir(), "totals.xlsx")
	sheet := SetSheet(
		"Summary",
		"SELECT name, quantity, amount FROM summary",
		"Name,Quantity,Amount",
		true,
		2,
		[][]interface{}{
			{"A", 2, 10.5},
			{"B", 3, 20.5},
		},
	)

	if err := NewSpreadSheet(output, []*Sheet{sheet}).Create(); err != nil {
		t.Fatalf("Create() returned error: %v", err)
	}

	book, err := excelize.OpenFile(output)
	if err != nil {
		t.Fatalf("OpenFile() returned error: %v", err)
	}
	defer func() {
		if err := book.Close(); err != nil {
			t.Errorf("Close() returned error: %v", err)
		}
	}()

	if got, err := book.GetCellValue("Summary", "A4"); err != nil || got != "Total/总计" {
		t.Fatalf("A4 = %q, %v; want total label", got, err)
	}
	for cell, want := range map[string]string{
		"B4": "SUM(B2:B3)",
		"C4": "SUM(C2:C3)",
	} {
		got, err := book.GetCellFormula("Summary", cell)
		if err != nil {
			t.Fatalf("GetCellFormula(%s) returned error: %v", cell, err)
		}
		if got != want {
			t.Errorf("formula %s = %q; want %q", cell, got, want)
		}
	}
}

func TestSpreadSheet_StreamWritesRowsFormulasAndCleansSpool(t *testing.T) {
	output := filepath.Join(t.TempDir(), "stream.xlsx")
	sheet := SetSheetStream(
		"Events",
		"SELECT occurred_at, payload, amount FROM events",
		"OccurredAt,Payload,Amount",
		true,
		3,
		1,
	)
	spoolPath := sheet.spoolPath
	rows := [][]interface{}{
		{time.Date(2026, time.June, 1, 10, 0, 0, 0, time.UTC), []byte("alpha"), 10.5},
		{time.Date(2026, time.June, 1, 11, 0, 0, 0, time.UTC), []byte("beta"), 20.5},
	}
	for _, row := range rows {
		if err := sheet.AppendRow(row); err != nil {
			t.Fatalf("AppendRow() returned error: %v", err)
		}
	}
	if got := sheet.GetRowCount(); got != len(rows) {
		t.Fatalf("GetRowCount() = %d; want %d", got, len(rows))
	}

	if err := NewSpreadSheet(output, []*Sheet{sheet}).Create(); err != nil {
		t.Fatalf("Create() returned error: %v", err)
	}
	if _, err := os.Stat(spoolPath); !os.IsNotExist(err) {
		t.Fatalf("stream spool still exists after Create(): %v", err)
	}

	book, err := excelize.OpenFile(output)
	if err != nil {
		t.Fatalf("OpenFile() returned error: %v", err)
	}
	defer func() {
		if err := book.Close(); err != nil {
			t.Errorf("Close() returned error: %v", err)
		}
	}()

	if got, err := book.GetCellValue("Events", "B2"); err != nil || got != "alpha" {
		t.Fatalf("B2 = %q, %v; want alpha", got, err)
	}
	if got, err := book.GetCellFormula("Events", "C4"); err != nil || got != "SUM(C2:C3)" {
		t.Fatalf("C4 formula = %q, %v; want SUM(C2:C3)", got, err)
	}
	panes, err := book.GetPanes("Events")
	if err != nil {
		t.Fatalf("GetPanes() returned error: %v", err)
	}
	if !panes.Freeze || panes.YSplit != 1 || panes.TopLeftCell != "A2" {
		t.Fatalf("unexpected frozen panes: %+v", panes)
	}
}

func TestSpreadSheet_StreamCleansSpoolAfterCreateError(t *testing.T) {
	output := filepath.Join(t.TempDir(), "invalid-stream.xlsx")
	sheet := SetSheetStream("Invalid", "SELECT value", "Name,Value", true, 1, 10)
	spoolPath := sheet.spoolPath
	if err := sheet.AppendRow([]interface{}{"A", 1}); err != nil {
		t.Fatalf("AppendRow() returned error: %v", err)
	}

	if err := NewSpreadSheet(output, []*Sheet{sheet}).Create(); err == nil {
		t.Fatal("Create() error = nil; want invalid sum column error")
	}
	if _, err := os.Stat(spoolPath); !os.IsNotExist(err) {
		t.Fatalf("stream spool still exists after Create() failure: %v", err)
	}
}

func TestSpreadSheet_AtomicallyReplacesExistingWorkbook(t *testing.T) {
	dir := t.TempDir()
	output := filepath.Join(dir, "report.xlsx")
	if err := os.WriteFile(output, []byte("previous workbook"), 0o600); err != nil {
		t.Fatalf("write previous workbook: %v", err)
	}
	sheet := SetSheet("Data", "SELECT value", "Value", false, 0, [][]interface{}{{"new"}})

	if err := NewSpreadSheet(output, []*Sheet{sheet}).Create(); err != nil {
		t.Fatalf("Create() returned error: %v", err)
	}
	book, err := excelize.OpenFile(output)
	if err != nil {
		t.Fatalf("published workbook cannot be opened: %v", err)
	}
	if err := book.Close(); err != nil {
		t.Fatalf("Close() returned error: %v", err)
	}
	assertNoPublishArtifacts(t, dir, "report.xlsx")
}

func TestSpreadSheet_PublishFailureCleansTempAndPreservesTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "report.xlsx")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatalf("create target directory: %v", err)
	}
	sheet := SetSheet("Data", "SELECT value", "Value", false, 0, [][]interface{}{{"new"}})

	if err := NewSpreadSheet(target, []*Sheet{sheet}).Create(); err == nil {
		t.Fatal("Create() error = nil; want publish failure")
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatalf("target was removed after publish failure: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("target changed after publish failure")
	}
	assertNoPublishArtifacts(t, dir, "report.xlsx")
}

func assertNoPublishArtifacts(t *testing.T, dir, base string) {
	t.Helper()
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for _, pattern := range []string{"." + stem + ".tmp-*" + ext, "." + base + ".backup-*"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			t.Fatalf("glob publish artifacts: %v", err)
		}
		if len(matches) != 0 {
			t.Fatalf("publish artifacts were not cleaned: %v", matches)
		}
	}
}
