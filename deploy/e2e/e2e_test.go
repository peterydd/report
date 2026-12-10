//go:build e2e

/*
Package e2e - end-to-end test harness.
包 e2e - 端到端测试工具。

This package exercises the full report pipeline against real services spun
up by deploy/docker/docker-compose.e2e.yml (MySQL 8.0 + STARTTLS Mailpit). It is
opt-in: skipped unless REPORT_INTEGRATION=1 AND REPORT_E2E=1 are set.

Run from the repository root:
  docker compose -f deploy/docker/docker-compose.e2e.yml up -d
  REPORT_INTEGRATION=1 REPORT_E2E=1 \
      go test -count=1 -tags e2e ./deploy/e2e/...
  docker compose -f deploy/docker/docker-compose.e2e.yml down

Build tag `e2e` keeps this file out of the default `go test ./...` run.
*/

package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peterydd/report/internal/app"
	"github.com/peterydd/report/pkg/config"
	"github.com/xuri/excelize/v2"
)

// configDir resolves the absolute path of deploy/e2e/fixtures/config so
// viper.AddConfigPath can pick up config.yaml regardless of the test binary's
// working directory (which is package-specific when go test runs).
// configDir 解析 deploy/e2e/fixtures/config 的绝对路径，使 viper 在任意
// 工作目录下都能找到 config.yaml。
func configDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve test file path")
	}
	return filepath.Join(filepath.Dir(file), "fixtures", "config")
}

// mailpitMessages is the trimmed Mailpit /api/v1/messages response shape.
// mailpitMessages 是 Mailpit /api/v1/messages 响应中测试所需的字段。
type mailpitMessages struct {
	Total    int `json:"total"`
	Messages []struct {
		ID      string `json:"ID"`
		Subject string `json:"Subject"`
		Snippet string `json:"Snippet"`
		To      []struct {
			Address string `json:"Address"`
		} `json:"To"`
	} `json:"messages"`
}

type mailpitMessage struct {
	ID          string `json:"ID"`
	Attachments []struct {
		PartID      string `json:"PartID"`
		FileName    string `json:"FileName"`
		ContentType string `json:"ContentType"`
		Size        int64  `json:"Size"`
	} `json:"Attachments"`
}

// TestE2E_FullPipeline spins up the App against MySQL + Mailpit, runs the
// report, and asserts that:
//  1. Run() returns nil when all report steps succeed
//  2. An .xlsx file is produced in the test working directory
//  3. The workbook contains the expected sheet, headers, and rows
//  4. Mailpit receives the expected message and an attachment identical to
//     the generated workbook
//
// TestE2E_FullPipeline 启动 App 连接 MySQL + Mailpit，运行报表并断言：
//  1. 所有报表步骤成功时 Run() 返回 nil
//  2. 当前工作目录生成 .xlsx 文件
//  3. 工作簿包含预期 Sheet、表头和数据行
//  4. Mailpit 收到预期邮件，且附件与生成的工作簿完全一致
func TestE2E_FullPipeline(t *testing.T) {
	if os.Getenv("REPORT_E2E") == "" {
		t.Skip("set REPORT_INTEGRATION=1 REPORT_E2E=1 to run end-to-end tests")
	}
	if os.Getenv("REPORT_INTEGRATION") == "" {
		t.Fatal("REPORT_E2E=1 requires REPORT_INTEGRATION=1")
	}

	// Make viper look at our fixture directory.
	// 指引 viper 加载 fixture 配置目录。
	dir := configDir(t)

	// Wait up to 30s for MySQL to become reachable so docker compose has
	// time to finish initialising the schema.
	// 等待 MySQL 最多 30s 以便 docker compose 完成 schema 初始化。
	if err := waitForPort("127.0.0.1:13306", 30*time.Second); err != nil {
		t.Fatalf("MySQL is not reachable; start the E2E stack first: %v", err)
	}
	if err := waitForHTTP("http://127.0.0.1:8025/api/v1/messages", 30*time.Second); err != nil {
		t.Fatalf("Mailpit is not reachable; start the E2E stack first: %v", err)
	}

	// Clear any leftover Mailpit messages from a previous run.
	// 清空 Mailpit 上一轮残留的邮件。
	resetMailpit(t)

	// Load the e2e config fixture explicitly so the test is independent
	// of whatever config.yaml the developer happens to have in the cwd.
	// 显式加载 e2e 配置 fixture，使测试不依赖开发机当前目录的 config.yaml。
	conf, err := config.NewConfigFromPath(dir)
	if err != nil {
		t.Fatalf("load e2e config: %v", err)
	}

	// Run the report through the App's DI-aware constructor with
	// production collaborators (real MySQL + real SMTP).
	// 用 DI 感知构造函数跑报表，注入生产协作者（真实 MySQL + 真实 SMTP）。
	a := app.NewAppWithDeps(conf, nil)
	if err := a.Run(); err != nil {
		t.Fatalf("app.Run() failed: %v", err)
	}

	// 1. Excel file exists in cwd.
	// 1. 当前目录有 .xlsx 生成。
	xlsx, err := findXLSX(".")
	if err != nil {
		t.Fatalf("expected an .xlsx report: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join(".", xlsx.Name())) })
	if xlsx.Size() == 0 {
		t.Errorf("xlsx %s is empty", xlsx.Name())
	}
	workbookPath := filepath.Join(".", xlsx.Name())
	workbookBytes, err := os.ReadFile(workbookPath)
	if err != nil {
		t.Fatalf("read generated workbook: %v", err)
	}
	assertWorkbookContents(t, bytes.NewReader(workbookBytes))

	// 2. Mailpit received exactly one message.
	// 2. Mailpit 收到恰好一封邮件。
	msgs := fetchMailpit(t)
	if msgs.Total != 1 {
		t.Fatalf("expected 1 Mailpit message, got %d", msgs.Total)
	}
	m := msgs.Messages[0]
	if m.Subject != "E2E Orders Report" {
		t.Errorf("unexpected subject: %q", m.Subject)
	}
	if len(m.To) != 1 || m.To[0].Address != "qa@report.local" {
		t.Errorf("unexpected recipient: %+v", m.To)
	}
	if !bytes.Contains([]byte(m.Snippet), []byte("orders report attached")) {
		t.Errorf("body snippet missing expected fragment; got: %s", m.Snippet)
	}
	if m.ID == "" {
		t.Fatal("Mailpit message is missing its ID")
	}
	detail := fetchMailpitMessage(t, m.ID)
	if len(detail.Attachments) != 1 {
		t.Fatalf("attachment count = %d; want 1", len(detail.Attachments))
	}
	attachment := detail.Attachments[0]
	if attachment.FileName != xlsx.Name() {
		t.Errorf("attachment filename = %q; want %q", attachment.FileName, xlsx.Name())
	}
	if attachment.ContentType != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Errorf("attachment content type = %q", attachment.ContentType)
	}
	if attachment.Size == 0 {
		t.Fatal("attachment is empty")
	}
	attachmentBytes := fetchMailpitAttachment(t, m.ID, attachment.PartID)
	if !bytes.Equal(attachmentBytes, workbookBytes) {
		t.Fatal("email attachment bytes differ from the generated workbook")
	}
	assertWorkbookContents(t, bytes.NewReader(attachmentBytes))
}

func assertWorkbookContents(t *testing.T, data io.Reader) {
	t.Helper()
	workbook, err := excelize.OpenReader(data)
	if err != nil {
		t.Fatalf("open workbook: %v", err)
	}
	defer workbook.Close()
	if got := workbook.GetSheetList(); len(got) != 1 || got[0] != "Orders" {
		t.Fatalf("sheet list = %v; want [Orders]", got)
	}
	rows, err := workbook.GetRows("Orders")
	if err != nil {
		t.Fatalf("read Orders rows: %v", err)
	}
	if len(rows) != 4 {
		t.Fatalf("Orders row count = %d; want header plus 3 records", len(rows))
	}
	wantHeader := []string{"ID", "Customer", "Amount", "Created"}
	if !equalStrings(rows[0], wantHeader) {
		t.Fatalf("Orders header = %v; want %v", rows[0], wantHeader)
	}
	wantRows := [][]string{{"1", "alice"}, {"2", "bob"}, {"3", "carol"}}
	for i, want := range wantRows {
		if len(rows[i+1]) < len(want) || !equalStrings(rows[i+1][:len(want)], want) {
			t.Errorf("Orders row %d prefix = %v; want %v", i+2, rows[i+1], want)
		}
	}
}

func equalStrings(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// waitForPort polls a TCP address until it accepts connections or the
// timeout expires. Used to give docker compose time to start MySQL.
// waitForPort 轮询 TCP 端口直到可连接或超时。用于等 docker compose 启动 MySQL。
func waitForPort(addr string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		conn, err := dialTCP(addr)
		if err == nil {
			conn.Close()
			return nil
		}
		lastErr = err
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for %s: %w", addr, lastErr)
}

// waitForHTTP polls an HTTP URL until it returns 2xx or the timeout expires.
// waitForHTTP 轮询 HTTP URL 直到返回 2xx 或超时。
func waitForHTTP(url string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode/100 == 2 {
				return nil
			}
			lastErr = fmt.Errorf("status %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(500 * time.Millisecond)
	}
	return fmt.Errorf("timeout waiting for %s: %w", url, lastErr)
}

// resetMailpit deletes all messages currently held by Mailpit.
// resetMailpit 删除 Mailpit 当前持有的所有邮件。
func resetMailpit(t *testing.T) {
	t.Helper()
	req, err := http.NewRequest(http.MethodDelete, "http://127.0.0.1:8025/api/v1/messages", nil)
	if err != nil {
		t.Fatalf("create Mailpit reset request: %v", err)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("reset Mailpit inbox: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read Mailpit reset response: %v", err)
	}
	if resp.StatusCode/100 != 2 {
		t.Fatalf("reset Mailpit inbox returned %s: %s", resp.Status, body)
	}
}

// fetchMailpit returns the current Mailpit inbox via /api/v1/messages.
// fetchMailpit 通过 /api/v1/messages 拉取 Mailpit 当前收件箱。
func fetchMailpit(t *testing.T) mailpitMessages {
	t.Helper()
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get("http://127.0.0.1:8025/api/v1/messages")
	if err != nil {
		t.Fatalf("fetchMailpit: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read Mailpit response: %v", err)
	}
	if resp.StatusCode/100 != 2 {
		t.Fatalf("fetch Mailpit inbox returned %s: %s", resp.Status, body)
	}
	var out mailpitMessages
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode Mailpit response: %v (body=%s)", err, body)
	}
	return out
}

func fetchMailpitMessage(t *testing.T, id string) mailpitMessage {
	t.Helper()
	url := "http://127.0.0.1:8025/api/v1/message/" + id
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(url)
	if err != nil {
		t.Fatalf("fetch Mailpit message: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read Mailpit message: %v", err)
	}
	if resp.StatusCode/100 != 2 {
		t.Fatalf("fetch Mailpit message returned %s: %s", resp.Status, body)
	}
	var out mailpitMessage
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode Mailpit message: %v (body=%s)", err, body)
	}
	return out
}

func fetchMailpitAttachment(t *testing.T, id, partID string) []byte {
	t.Helper()
	url := "http://127.0.0.1:8025/api/v1/message/" + id + "/part/" + partID
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(url)
	if err != nil {
		t.Fatalf("fetch Mailpit attachment: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read Mailpit attachment: %v", err)
	}
	if resp.StatusCode/100 != 2 {
		t.Fatalf("fetch Mailpit attachment returned %s: %s", resp.Status, body)
	}
	return body
}

// dialTCP opens a TCP connection to the supplied host:port and closes it
// immediately. Used as a cheap reachability probe.
// dialTCP 打开到 host:port 的 TCP 连接后立即关闭，用作轻量级可达性探测。
func dialTCP(addr string) (net.Conn, error) {
	return net.DialTimeout("tcp", addr, 2*time.Second)
}

// findXLSX returns the first .xlsx file in dir. The test fails if no
// report was produced.
// findXLSX 返回 dir 中第一个 .xlsx 文件；没有则测试失败。
func findXLSX(dir string) (os.FileInfo, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var latest os.FileInfo
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if filepath.Ext(e.Name()) == ".xlsx" && strings.HasPrefix(e.Name(), "e2e_orders_") {
			info, err := e.Info()
			if err != nil {
				return nil, fmt.Errorf("inspect %s: %w", e.Name(), err)
			}
			if latest == nil || info.ModTime().After(latest.ModTime()) {
				latest = info
			}
		}
	}
	if latest == nil {
		return nil, fmt.Errorf("no e2e_orders_*.xlsx file in %s", dir)
	}
	return latest, nil
}
