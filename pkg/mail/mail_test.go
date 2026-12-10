package mail

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	stdmail "net/mail"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSend(t *testing.T) {
	if os.Getenv("REPORT_INTEGRATION") == "" {
		t.Skip("skipping integration test: set REPORT_INTEGRATION=1 to send a real email")
	}
	sm := NewSendMail("smtp.example.com", "25", "test@example.com", "password", false, 30*time.Second)
	err := sm.Send(&Message{
		from:        "test@example.com",
		to:          []string{"test@outlook.com", "test@qq.com"},
		cc:          []string{"test@gmail.com"},
		bcc:         []string{"test@189.cn"},
		subject:     "test主题",
		body:        "test正文",
		contentType: "text/plain;charset=utf-8",
		attachment: &Attach{
			name:        "../excel/test.xlsx",
			contentType: "text/plain;charset=utf-8",
			withFile:    true,
		},
	})
	if err != nil {
		t.Errorf("发送邮件失败: %v", err)
	}
}

// TestSanitizeHeaderValue verifies CR/LF injection is stripped from a
// single header value so attackers controlling the config cannot
// inject extra SMTP commands.
// TestSanitizeHeaderValue 验证 CR/LF 注入会从单个 header 值中剥离，
// 防止控制配置的攻击者注入额外 SMTP 命令。
func TestSanitizeHeaderValue(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"plain", "plain"},
		{"with\r\nBcc: attacker@evil", "withBcc: attacker@evil"},
		{"line1\nline2", "line1line2"},
		{"line1\rline2", "line1line2"},
		{"\r\nBcc: x", "Bcc: x"},
	}
	for _, tt := range tests {
		got := sanitizeHeaderValue(tt.in)
		if got != tt.want {
			t.Errorf("sanitizeHeaderValue(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestSanitizeHeaders verifies the in-place sanitiser removes CR/LF
// from every value in the header map.
// TestSanitizeHeaders 验证原地清理器会从 header map 的每个值中
// 剥离 CR/LF。
func TestSanitizeHeaders(t *testing.T) {
	h := map[string]string{
		"From":    "f@x",
		"To":      "t@x\r\nBcc: evil@x",
		"Subject": "hello\nbye",
	}
	sanitizeHeaders(h)
	if h["To"] != "t@xBcc: evil@x" {
		t.Errorf("To header not sanitised: %q", h["To"])
	}
	if h["Subject"] != "hellobye" {
		t.Errorf("Subject header not sanitised: %q", h["Subject"])
	}
	if h["From"] != "f@x" {
		t.Errorf("From header changed unexpectedly: %q", h["From"])
	}
}

func TestWriteMIMEMessageStreamsAttachment(t *testing.T) {
	payload := bytes.Repeat([]byte("streamed attachment payload\n"), 128)
	message := SetMessage(
		"from@example.com",
		[]string{"to@example.com"},
		[]string{"copy@example.com"},
		[]string{"hidden@example.com"},
		"月度报表",
		"report body",
		"text/plain; charset=utf-8",
		SetAttach("月度报表.xlsx", "application/octet-stream", true),
	)

	var raw bytes.Buffer
	if err := writeMIMEMessage(&raw, message, bytes.NewReader(payload)); err != nil {
		t.Fatalf("writeMIMEMessage() returned error: %v", err)
	}
	if bytes.Contains(raw.Bytes(), []byte("hidden@example.com")) {
		t.Fatal("BCC recipient leaked into MIME message")
	}

	parsed, err := stdmail.ReadMessage(bytes.NewReader(raw.Bytes()))
	if err != nil {
		t.Fatalf("ReadMessage() returned error: %v", err)
	}
	if parsed.Header.Get("Bcc") != "" {
		t.Fatalf("Bcc header = %q, want empty", parsed.Header.Get("Bcc"))
	}
	if _, err := time.Parse(time.RFC1123Z, parsed.Header.Get("Date")); err != nil {
		t.Fatalf("Date header is not RFC1123Z: %v", err)
	}

	mediaType, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("ParseMediaType() returned error: %v", err)
	}
	if mediaType != "multipart/mixed" {
		t.Fatalf("media type = %q, want multipart/mixed", mediaType)
	}
	reader := multipart.NewReader(parsed.Body, params["boundary"])
	bodyPart, err := reader.NextPart()
	if err != nil {
		t.Fatalf("read body part: %v", err)
	}
	body, err := io.ReadAll(bodyPart)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(body) != message.body {
		t.Errorf("body = %q, want %q", body, message.body)
	}

	attachmentPart, err := reader.NextPart()
	if err != nil {
		t.Fatalf("read attachment part: %v", err)
	}
	if got := attachmentPart.FileName(); got != "月度报表.xlsx" {
		t.Fatalf("attachment filename = %q, want %q", got, "月度报表.xlsx")
	}
	encoded, err := io.ReadAll(attachmentPart)
	if err != nil {
		t.Fatalf("read attachment: %v", err)
	}
	for _, line := range strings.Split(string(encoded), "\r\n") {
		if len(line) > 76 {
			t.Fatalf("base64 line length = %d, want <= 76", len(line))
		}
	}
	decoded, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, bytes.NewReader(encoded)))
	if err != nil {
		t.Fatalf("decode attachment: %v", err)
	}
	if !bytes.Equal(decoded, payload) {
		t.Fatal("decoded attachment does not match source payload")
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected end of MIME parts, got %v", err)
	}
}

func TestWriteMIMEMessageWithoutAttachment(t *testing.T) {
	message := SetMessage(
		"from@example.com",
		[]string{"to@example.com"},
		nil,
		nil,
		"subject",
		"body",
		"",
		nil,
	)
	var raw bytes.Buffer
	if err := writeMIMEMessage(&raw, message, nil); err != nil {
		t.Fatalf("writeMIMEMessage() returned error: %v", err)
	}
	parsed, err := stdmail.ReadMessage(bytes.NewReader(raw.Bytes()))
	if err != nil {
		t.Fatalf("ReadMessage() returned error: %v", err)
	}
	_, params, err := mime.ParseMediaType(parsed.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("ParseMediaType() returned error: %v", err)
	}
	reader := multipart.NewReader(parsed.Body, params["boundary"])
	part, err := reader.NextPart()
	if err != nil {
		t.Fatalf("read body part: %v", err)
	}
	if got := part.Header.Get("Content-Type"); got != "text/plain; charset=utf-8" {
		t.Errorf("default body content type = %q", got)
	}
	if _, err := reader.NextPart(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected one MIME part, got %v", err)
	}
}

func TestWriteMIMEMessageErrors(t *testing.T) {
	var raw bytes.Buffer
	if err := writeMIMEMessage(&raw, nil, nil); err == nil {
		t.Fatal("expected nil message error")
	}

	message := SetMessage(
		"from@example.com",
		[]string{"to@example.com"},
		nil,
		nil,
		"subject",
		"body",
		"text/plain",
		SetAttach("report.xlsx", "application/octet-stream", true),
	)
	raw.Reset()
	if err := writeMIMEMessage(&raw, message, nil); err == nil {
		t.Fatal("expected missing attachment reader error")
	}

	readErr := errors.New("read failed")
	raw.Reset()
	err := writeMIMEMessage(&raw, message, errorReader{err: readErr})
	if !errors.Is(err, readErr) {
		t.Fatalf("error = %v, want wrapped read error", err)
	}
}

type errorReader struct{ err error }

func (r errorReader) Read([]byte) (int, error) { return 0, r.err }

func TestSendRejectsNilMessage(t *testing.T) {
	sm := NewSendMail("smtp.example.com", "587", "user", "password", false, time.Second)
	if err := sm.Send(nil); err == nil {
		t.Fatal("expected nil message error")
	}
}

func TestSendContextRejectsCanceledContext(t *testing.T) {
	sm := NewSendMail("smtp.example.com", "587", "user", "password", false, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	message := SetMessage("from@example.com", []string{"to@example.com"}, nil, nil, "subject", "body", "text/plain", nil)
	if err := sm.SendContext(ctx, message); !errors.Is(err, context.Canceled) {
		t.Fatalf("SendContext() error = %v; want context.Canceled", err)
	}
}

func TestMockMailSendContextCancellation(t *testing.T) {
	mock := NewMockMail()
	mock.SetSendWait(make(chan struct{}))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- mock.SendContext(ctx, SetMessage("from@example.com", []string{"to@example.com"}, nil, nil, "subject", "body", "text/plain", nil))
	}()
	deadline := time.Now().Add(time.Second)
	for mock.GetSendCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("SendContext() error = %v; want context.Canceled", err)
	}
}
