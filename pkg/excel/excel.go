/*
Package excel - Excel file generation and manipulation.
包 excel - Excel文件生成和操作。

This package provides functionality for:
- Creating Excel files with multiple sheets
- Setting headers and data rows
- Formulas and auto-sum calculations
- Frozen pane support for large datasets
- Streaming mode for memory-efficient processing

Features / 功能特性:
- Multiple sheets per workbook / 每个工作簿支持多个工作表
- Custom column headers / 自定义列标题
- Auto-sum calculations / 自动求和计算
- Row freeze (header freeze) / 行冻结（表头冻结）
- Streaming mode for large data / 大数据流式处理模式
*/
package excel

import (
	"bufio"
	"encoding/gob"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/xuri/excelize/v2"
)

// conf represents a workbook configuration.
type conf struct {
	name   string   // Workbook name / 工作簿名称
	sheets []*Sheet // Sheets in the workbook / 工作簿中的工作表
}

// Sheet represents a single worksheet with data and configuration.
type Sheet struct {
	name           string          // Sheet name / 工作表名称
	sql            string          // SQL query (for reference) / SQL查询（用于参考）
	column         string          // Column headers comma-separated / 逗号分隔的列标题
	isSum          bool            // Enable auto-sum feature / 启用自动求和
	sumBeginColumn int             // Starting column for summation / 开始求和的列
	data           [][]interface{} // Sheet data / 工作表数据
	batchSize      int             // Batch size for streaming mode / 流式处理批次大小
	enableStream   bool            // Enable streaming mode / 启用流式处理
	rowCount       int             // Row count in streaming mode / 流式模式下的行数
	spoolPath      string
	spoolFile      *os.File
	spoolWriter    *bufio.Writer
	spoolEncoder   *gob.Encoder
	spoolErr       error
}

func init() {
	// database/sql drivers may return time.Time values, which gob requires
	// to be registered when encoded through an interface value.
	gob.Register(time.Time{})
}

// SpreadSheet represents a complete Excel workbook.
type SpreadSheet struct {
	*conf
}

// NewSpreadSheet creates a new spreadsheet with the specified sheets.
func NewSpreadSheet(name string, sheets []*Sheet) *SpreadSheet {
	return &SpreadSheet{
		conf: &conf{
			name:   name,
			sheets: sheets,
		},
	}
}

// SetSheet creates a new sheet with pre-loaded data.
// This is suitable for small to medium datasets.
func SetSheet(name, sql, column string, isSum bool, sumBeginColumn int, data [][]interface{}) *Sheet {
	return &Sheet{
		name:           name,
		sql:            sql,
		column:         column,
		isSum:          isSum,
		sumBeginColumn: sumBeginColumn,
		data:           data,
		batchSize:      10000,
		enableStream:   false,
	}
}

// SetSheetStream creates a new sheet with streaming support.
// This is suitable for large datasets where data is added incrementally.
func SetSheetStream(name, sql, column string, isSum bool, sumBeginColumn int, batchSize int) *Sheet {
	if batchSize <= 0 {
		batchSize = 10000
	}
	f, err := os.CreateTemp("", "report-sheet-*.gob")
	sheet := &Sheet{
		name:           name,
		sql:            sql,
		column:         column,
		isSum:          isSum,
		sumBeginColumn: sumBeginColumn,
		data:           make([][]interface{}, 0),
		batchSize:      batchSize,
		enableStream:   true,
		rowCount:       0,
	}
	if err != nil {
		sheet.spoolErr = fmt.Errorf("create streaming sheet spool: %w", err)
		return sheet
	}
	sheet.spoolPath = f.Name()
	sheet.spoolFile = f
	sheet.spoolWriter = bufio.NewWriter(f)
	sheet.spoolEncoder = gob.NewEncoder(sheet.spoolWriter)
	return sheet
}

// AddRow adds a row of data to the sheet (streaming mode).
func (s *Sheet) AddRow(row []interface{}) {
	if err := s.AppendRow(row); err != nil {
		s.spoolErr = err
	}
}

// AppendRow writes a row to a temporary spool file so streaming sheets do
// not retain the complete result set in memory.
func (s *Sheet) AppendRow(row []interface{}) error {
	if !s.enableStream {
		return fmt.Errorf("sheet %s is not in streaming mode", s.name)
	}
	if s.spoolErr != nil {
		return s.spoolErr
	}
	if s.spoolWriter == nil {
		return fmt.Errorf("streaming sheet %s is closed", s.name)
	}
	if err := s.spoolEncoder.Encode(row); err != nil {
		s.spoolErr = fmt.Errorf("spool row for sheet %s: %w", s.name, err)
		return s.spoolErr
	}
	s.rowCount++
	if s.rowCount%s.batchSize == 0 {
		if err := s.spoolWriter.Flush(); err != nil {
			s.spoolErr = fmt.Errorf("flush spool for sheet %s: %w", s.name, err)
			return s.spoolErr
		}
	}
	return nil
}

// Cleanup closes and removes the temporary row spool, if present.
func (s *Sheet) Cleanup() {
	if s.spoolWriter != nil {
		_ = s.spoolWriter.Flush()
		s.spoolWriter = nil
	}
	s.spoolEncoder = nil
	if s.spoolFile != nil {
		_ = s.spoolFile.Close()
		s.spoolFile = nil
	}
	if s.spoolPath != "" {
		_ = os.Remove(s.spoolPath)
		s.spoolPath = ""
	}
}

// GetRowCount returns the number of data rows in the sheet.
func (s *Sheet) GetRowCount() int {
	if s.enableStream {
		return s.rowCount
	}
	return len(s.data)
}

// ClearData clears all data from the sheet (for memory optimization).
func (s *Sheet) ClearData() {
	if s.enableStream {
		s.Cleanup()
		f, err := os.CreateTemp("", "report-sheet-*.gob")
		if err != nil {
			s.spoolErr = fmt.Errorf("recreate streaming sheet spool: %w", err)
			s.rowCount = 0
			return
		}
		s.spoolPath = f.Name()
		s.spoolFile = f
		s.spoolWriter = bufio.NewWriter(f)
		s.spoolEncoder = gob.NewEncoder(s.spoolWriter)
		s.spoolErr = nil
		s.rowCount = 0
		return
	}
	s.data = make([][]interface{}, 0)
}

// Create generates the Excel file with all sheets and their data.
func (s *SpreadSheet) Create() error {
	defer func() {
		for _, sheet := range s.sheets {
			if sheet.enableStream {
				sheet.Cleanup()
			}
		}
	}()
	f := excelize.NewFile()
	fileClosed := false
	defer func() {
		if !fileClosed {
			if err := f.Close(); err != nil {
				log.Printf("failed to close Excel file: %v", err)
			}
		}
	}()

	for _, st := range s.sheets {
		_, err := f.NewSheet(st.name)
		if err != nil {
			return fmt.Errorf("failed to create worksheet %s: %w", st.name, err)
		}

		columns := strings.Split(st.column, ",")
		rowCount := len(st.data)
		if st.enableStream {
			rowCount = st.rowCount
			if st.spoolErr != nil {
				return st.spoolErr
			}
			if st.spoolWriter != nil {
				if err := st.spoolWriter.Flush(); err != nil {
					return fmt.Errorf("flush streaming sheet %s: %w", st.name, err)
				}
				st.spoolWriter = nil
			}
			if st.spoolFile != nil {
				if err := st.spoolFile.Close(); err != nil {
					return fmt.Errorf("close streaming sheet %s spool: %w", st.name, err)
				}
				st.spoolFile = nil
			}
		}
		if st.enableStream {
			if err := writeStreamSheet(f, st, columns, rowCount); err != nil {
				return err
			}
		} else {
			if err := f.SetPanes(st.name, frozenHeaderPanes()); err != nil {
				return fmt.Errorf("set frozen panes for sheet %s: %w", st.name, err)
			}
			if err := f.SetSheetRow(st.name, "A1", &columns); err != nil {
				return fmt.Errorf("failed to set header row: %w", err)
			}
			for i := range st.data {
				startCell, _ := excelize.JoinCellName("A", i+2)
				if err := f.SetSheetRow(st.name, startCell, &st.data[i]); err != nil {
					return fmt.Errorf("failed to write data row: %w", err)
				}
			}
		}

		if st.isSum && !st.enableStream {
			if st.sumBeginColumn < 2 || st.sumBeginColumn > len(columns) {
				return fmt.Errorf("sheet %s has invalid sumBeginColumn %d", st.name, st.sumBeginColumn)
			}
			totalRow := rowCount + 2
			labelCell, _ := excelize.JoinCellName("A", totalRow)
			if err := f.SetCellValue(st.name, labelCell, "Total/总计"); err != nil {
				return fmt.Errorf("write total label for sheet %s: %w", st.name, err)
			}
			for column := st.sumBeginColumn; column <= len(columns); column++ {
				columnName, _ := excelize.ColumnNumberToName(column)
				first, _ := excelize.JoinCellName(columnName, 2)
				last, _ := excelize.JoinCellName(columnName, rowCount+1)
				totalCell, _ := excelize.JoinCellName(columnName, totalRow)
				if err := f.SetCellFormula(st.name, totalCell, "SUM("+first+":"+last+")"); err != nil {
					return fmt.Errorf("write total formula for sheet %s: %w", st.name, err)
				}
			}
		}

	}

	if err := f.DeleteSheet("Sheet1"); err != nil {
		return fmt.Errorf("failed to delete default sheet: %w", err)
	}
	tempPath, err := createWorkbookTemp(s.name)
	if err != nil {
		return err
	}
	defer func() {
		if err := os.Remove(tempPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("failed to remove temporary workbook %s: %v", tempPath, err)
		}
	}()
	if err := f.SaveAs(tempPath); err != nil {
		return fmt.Errorf("failed to save Excel file: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("failed to close Excel file before publishing: %w", err)
	}
	fileClosed = true
	if err := replaceWorkbookFile(tempPath, s.name); err != nil {
		return err
	}

	return nil
}

// createWorkbookTemp reserves a temporary path beside the final workbook so
// the publish rename stays on the same filesystem.
func createWorkbookTemp(target string) (string, error) {
	dir := filepath.Dir(target)
	base := filepath.Base(target)
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	temp, err := os.CreateTemp(dir, "."+stem+".tmp-*"+ext)
	if err != nil {
		return "", fmt.Errorf("create temporary workbook beside %s: %w", target, err)
	}
	name := temp.Name()
	if err := temp.Close(); err != nil {
		_ = os.Remove(name)
		return "", fmt.Errorf("close temporary workbook %s: %w", name, err)
	}
	return name, nil
}

// replaceWorkbookFile atomically replaces target on platforms where rename
// supports replacement. Windows requires a backup-and-rollback fallback when
// the destination already exists.
func replaceWorkbookFile(tempPath, target string) error {
	if err := os.Rename(tempPath, target); err == nil {
		return nil
	} else {
		renameErr := fmt.Errorf("publish workbook %s: %w", target, err)
		info, statErr := os.Stat(target)
		if statErr != nil {
			return errors.Join(renameErr, fmt.Errorf("inspect existing workbook %s: %w", target, statErr))
		}
		if info.IsDir() {
			return renameErr
		}

		backup, backupErr := os.CreateTemp(filepath.Dir(target), "."+filepath.Base(target)+".backup-*")
		if backupErr != nil {
			return errors.Join(renameErr, fmt.Errorf("reserve workbook backup: %w", backupErr))
		}
		backupPath := backup.Name()
		if closeErr := backup.Close(); closeErr != nil {
			_ = os.Remove(backupPath)
			return errors.Join(renameErr, fmt.Errorf("close workbook backup: %w", closeErr))
		}
		if removeErr := os.Remove(backupPath); removeErr != nil {
			return errors.Join(renameErr, fmt.Errorf("prepare workbook backup: %w", removeErr))
		}
		if moveErr := os.Rename(target, backupPath); moveErr != nil {
			return errors.Join(renameErr, fmt.Errorf("backup existing workbook: %w", moveErr))
		}
		if moveErr := os.Rename(tempPath, target); moveErr != nil {
			restoreErr := os.Rename(backupPath, target)
			return errors.Join(
				renameErr,
				fmt.Errorf("publish workbook after backup: %w", moveErr),
				func() error {
					if restoreErr == nil {
						return nil
					}
					return fmt.Errorf("restore previous workbook: %w", restoreErr)
				}(),
			)
		}
		if removeErr := os.Remove(backupPath); removeErr != nil {
			log.Printf("failed to remove workbook backup %s: %v", backupPath, removeErr)
		}
		return nil
	}
}

func writeStreamSheet(f *excelize.File, sheet *Sheet, columns []string, rowCount int) (retErr error) {
	writer, err := f.NewStreamWriter(sheet.name)
	if err != nil {
		return fmt.Errorf("create stream writer for sheet %s: %w", sheet.name, err)
	}
	if err := writer.SetPanes(frozenHeaderPanes()); err != nil {
		return fmt.Errorf("set frozen panes for sheet %s: %w", sheet.name, err)
	}
	if err := writer.SetRow("A1", stringsToInterfaces(columns)); err != nil {
		return fmt.Errorf("write header for sheet %s: %w", sheet.name, err)
	}
	spool, err := os.Open(sheet.spoolPath)
	if err != nil {
		return fmt.Errorf("open spool for sheet %s: %w", sheet.name, err)
	}
	defer func() {
		if closeErr := spool.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close spool for sheet %s: %w", sheet.name, closeErr))
		}
	}()
	decoder := gob.NewDecoder(bufio.NewReader(spool))
	for i := 0; i < rowCount; i++ {
		var row []interface{}
		if err := decoder.Decode(&row); err != nil {
			return fmt.Errorf("read row %d for sheet %s: %w", i+1, sheet.name, err)
		}
		cell, _ := excelize.JoinCellName("A", i+2)
		if err := writer.SetRow(cell, row); err != nil {
			return fmt.Errorf("write row %d for sheet %s: %w", i+1, sheet.name, err)
		}
	}
	if sheet.isSum {
		startColumn := sheet.sumBeginColumn
		if startColumn < 2 || startColumn > len(columns) {
			return fmt.Errorf("sheet %s has invalid sumBeginColumn %d", sheet.name, startColumn)
		}
		row := make([]interface{}, len(columns))
		row[0] = "Total/总计"
		for col := startColumn; col <= len(columns); col++ {
			name, _ := excelize.ColumnNumberToName(col)
			first, _ := excelize.JoinCellName(name, 2)
			last, _ := excelize.JoinCellName(name, rowCount+1)
			row[col-1] = excelize.Cell{Formula: "SUM(" + first + ":" + last + ")"}
		}
		cell, _ := excelize.JoinCellName("A", rowCount+2)
		if err := writer.SetRow(cell, row); err != nil {
			return fmt.Errorf("write total row for sheet %s: %w", sheet.name, err)
		}
	}
	if err := writer.Flush(); err != nil {
		return fmt.Errorf("flush stream writer for sheet %s: %w", sheet.name, err)
	}
	return nil
}

func frozenHeaderPanes() *excelize.Panes {
	return &excelize.Panes{
		Freeze: true, Split: false, XSplit: 0, YSplit: 1,
		TopLeftCell: "A2", ActivePane: "bottomLeft",
	}
}

func stringsToInterfaces(values []string) []interface{} {
	result := make([]interface{}, len(values))
	for i := range values {
		result[i] = values[i]
	}
	return result
}
