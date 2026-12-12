/*
Package mail - Email sending functionality with SMTP support.
提供邮件发送功能，支持SMTP协议。

This package implements email sending with:
- SMTP authentication (PLAIN mechanism)
- TLS/STARTTLS encryption
- Multipart MIME messages
- Attachment support with base64 encoding
- CC/BCC recipient handling

Features / 功能特性:
- Support for multiple recipients (To, CC, BCC)
- HTML and plain text email content types
- File attachment with automatic base64 encoding
- Configurable connection timeout
- TLS certificate verification control
*/
package mail

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net"
	"net/smtp"
	"net/textproto"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Mail interface defines the contract for email services.
// 定义邮件服务的接口规范。
type Mail interface {
	// Auth performs SMTP authentication.
	// 执行SMTP认证。
	Auth()
	// Send sends an email message.
	// 发送邮件消息。
	Send(m *Message) error
	// SendContext sends an email with cancellation support.
	SendContext(ctx context.Context, m *Message) error
}

// smtpConf holds SMTP connection configuration.
// SMTP连接配置。
type smtpConf struct {
	host               string        // SMTP server hostname / SMTP服务器地址
	port               string        // SMTP server port / SMTP服务器端口
	username           string        // Authentication username / 认证用户名
	password           string        // Authentication password / 认证密码
	insecureSkipVerify bool          // Skip TLS certificate verification / 跳过TLS证书验证
	timeout            time.Duration // Complete SMTP transaction timeout / SMTP 全流程超时时间
}

// Message represents an email message with recipients, content, and optional attachments.
// 邮件消息结构，包含收件人、内容和可选附件。
type Message struct {
	from        string   // Sender email address / 发件人地址
	to          []string // Primary recipients / 主要收件人
	cc          []string // Carbon copy recipients / 抄送收件人
	bcc         []string // Blind carbon copy recipients / 密送收件人
	subject     string   // Email subject line / 邮件主题
	body        string   // Email body content / 邮件正文
	contentType string   // MIME content type (e.g., "text/html", "text/plain") / MIME内容类型
	attachment  *Attach  // Optional attachment / 可选附件
}

// SetMessage creates a new email message with specified parameters.
// 创建邮件消息。
func SetMessage(from string, to, cc, bcc []string, subject, body, contentType string, attachment *Attach) *Message {
	return &Message{
		from:        from,
		to:          to,
		cc:          cc,
		bcc:         bcc,
		subject:     subject,
		body:        body,
		contentType: contentType,
		attachment:  attachment,
	}
}

// Attach represents an email attachment.
// 邮件附件。
type Attach struct {
	name        string // Filename as displayed in email / 邮件中显示的文件名
	contentType string // MIME content type of the file / 文件的MIME类型
	withFile    bool   // Whether attachment has file content / 是否有文件内容
}

// SetAttach creates a new attachment configuration.
// 创建附件配置。
func SetAttach(name, contentType string, withFile bool) *Attach {
	return &Attach{
		name:        name,
		contentType: contentType,
		withFile:    withFile,
	}
}

// SendMail implements the Mail interface for SMTP email sending.
// SendMail实现Mail接口，提供SMTP邮件发送功能。
type SendMail struct {
	*smtpConf
	mu            sync.Mutex
	auth          smtp.Auth // SMTP authentication credentials / SMTP认证信息
	newSMTPClient func(net.Conn, string) (smtpSession, error)
}

type smtpSession interface {
	StartTLS(*tls.Config) error
	Auth(smtp.Auth) error
	Mail(string) error
	Rcpt(string) error
	Data() (io.WriteCloser, error)
	Quit() error
	Close() error
}

// NewSendMail creates a new SendMail instance with the specified configuration.
// 创建SendMail实例。
func NewSendMail(host, port, username, password string, insecureSkipVerify bool, timeout time.Duration) *SendMail {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	sm := &SendMail{
		smtpConf: &smtpConf{
			host:               host,
			port:               port,
			username:           username,
			password:           password,
			insecureSkipVerify: insecureSkipVerify,
			timeout:            timeout,
		},
	}
	sm.newSMTPClient = func(conn net.Conn, host string) (smtpSession, error) {
		return smtp.NewClient(conn, host)
	}
	return sm
}

// Auth performs SMTP authentication using PLAIN mechanism.
// 使用PLAIN机制执行SMTP认证。
func (sm *SendMail) Auth() {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if sm.insecureSkipVerify {
		log.Printf("WARNING: smtp.InsecureSkipVerify=true; TLS certificate verification is disabled (MITM risk).")
	}
	sm.auth = smtp.PlainAuth("", sm.username, sm.password, sm.host)
}

// Send sends an email message with the specified recipients and content.
// 发送邮件消息。
func (sm *SendMail) Send(m *Message) error {
	return sm.SendContext(context.Background(), m)
}

// SendContext sends an email while honoring caller cancellation and timeout.
func (sm *SendMail) SendContext(ctx context.Context, m *Message) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m == nil {
		return fmt.Errorf("message is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	transactionCtx, cancel := context.WithTimeout(ctx, sm.timeout)
	defer cancel()
	sm.Auth()
	sm.mu.Lock()
	auth := sm.auth
	sm.mu.Unlock()

	// Open the attachment before connecting so a local filesystem error does
	// not leave an SMTP transaction half-written. Contents are streamed later.
	var attachment *os.File
	if m.attachment != nil && m.attachment.withFile {
		var err error
		attachment, err = os.Open(m.attachment.name)
		if err != nil {
			return fmt.Errorf("failed to open attachment: %w", err)
		}
		defer func() {
			if closeErr := attachment.Close(); closeErr != nil {
				log.Printf("failed to close email attachment %s: %v", m.attachment.name, closeErr)
			}
		}()
	}

	// Build recipient list / 构建收件人列表
	rcpt := buildRecipients(m.to, m.cc, m.bcc)
	if len(rcpt) == 0 {
		return fmt.Errorf("at least one recipient is required")
	}

	// Connect to SMTP server with TLS / 使用TLS连接到SMTP服务器
	dialer := &net.Dialer{}
	conn, err := dialer.DialContext(transactionCtx, "tcp", net.JoinHostPort(sm.host, sm.port))
	if err != nil {
		return smtpContextError(transactionCtx, "failed to connect to SMTP server", err)
	}
	deadline, _ := transactionCtx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return fmt.Errorf("failed to set SMTP deadline: %w", err)
	}
	stopCancellation := context.AfterFunc(transactionCtx, func() {
		_ = conn.SetDeadline(time.Now())
	})
	defer stopCancellation()
	c, err := sm.newSMTPClient(conn, sm.host)
	if err != nil {
		clientErr := smtpContextError(transactionCtx, "failed to create SMTP client", err)
		if closeErr := conn.Close(); closeErr != nil {
			return errors.Join(clientErr, fmt.Errorf("close SMTP connection: %w", closeErr))
		}
		return clientErr
	}
	defer func() {
		if closeErr := c.Close(); closeErr != nil {
			log.Printf("failed to close SMTP client: %v", closeErr)
		}
	}()

	// Start TLS encryption / 启动TLS加密
	tlsConfig := &tls.Config{
		InsecureSkipVerify: sm.insecureSkipVerify,
		ServerName:         sm.host,
		// Enforce TLS 1.2 as the minimum protocol. Older versions
		// (SSL 3.0, TLS 1.0/1.1) have known weaknesses and are
		// disabled by Go 1.22+ defaults, but we set the field
		// explicitly to defend against accidental downgrades from
		// intermediate proxies or future Go changes.
		MinVersion: tls.VersionTLS12,
	}
	if err = c.StartTLS(tlsConfig); err != nil {
		return smtpContextError(transactionCtx, "failed to start TLS", err)
	}

	// Authenticate with SMTP server / SMTP服务器认证
	if err = c.Auth(auth); err != nil {
		return smtpContextError(transactionCtx, "SMTP authentication failed", err)
	}

	// Set sender / 设置发件人
	if err = c.Mail(m.from); err != nil {
		return smtpContextError(transactionCtx, "failed to set sender", err)
	}

	// Add recipients / 添加收件人
	for _, addr := range rcpt {
		if err = c.Rcpt(addr); err != nil {
			return smtpContextError(transactionCtx, "failed to set recipient "+addr, err)
		}
	}

	// Send email body / 发送邮件内容
	wc, err := c.Data()
	if err != nil {
		return smtpContextError(transactionCtx, "failed to open data writer", err)
	}
	if err := writeMIMEMessage(wc, m, attachment); err != nil {
		_ = wc.Close()
		return smtpContextError(transactionCtx, "failed to write email body", err)
	}
	err = wc.Close()
	if err != nil {
		return smtpContextError(transactionCtx, "failed to close data writer", err)
	}

	// Send QUIT command and close connection / 发送QUIT命令并关闭连接
	err = c.Quit()
	if err != nil {
		// A successful DATA close means the SMTP server accepted the message.
		// A failed QUIT must not turn delivery into a reported failure, or a
		// caller retry could send the same message twice.
		log.Printf("SMTP accepted the message, but closing the connection failed: %v", err)
	}

	return nil
}

func smtpContextError(ctx context.Context, action string, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s: %w", action, ctxErr)
	}
	return fmt.Errorf("%s: %w", action, err)
}

// writeMIMEMessage writes a complete MIME message directly to w. Attachment
// bytes are base64-encoded as they are read, keeping memory usage bounded.
func writeMIMEMessage(w io.Writer, m *Message, attachment io.Reader) error {
	if m == nil {
		return fmt.Errorf("message is required")
	}

	multipartWriter := multipart.NewWriter(w)
	contentType := mime.FormatMediaType("multipart/mixed", map[string]string{
		"boundary": multipartWriter.Boundary(),
	})
	headers := map[string]string{
		"From":         m.from,
		"To":           strings.Join(m.to, ","),
		"Cc":           strings.Join(m.cc, ","),
		"Subject":      mime.QEncoding.Encode("UTF-8", m.subject),
		"Content-Type": contentType,
		"Mime-Version": "1.0",
		"Date":         time.Now().Format(time.RFC1123Z),
	}
	sanitizeHeaders(headers)
	if err := writeHeader(w, headers); err != nil {
		return err
	}

	bodyType := sanitizeHeaderValue(m.contentType)
	if bodyType == "" {
		bodyType = "text/plain; charset=utf-8"
	}
	bodyHeader := make(textproto.MIMEHeader)
	bodyHeader.Set("Content-Type", bodyType)
	bodyPart, err := multipartWriter.CreatePart(bodyHeader)
	if err != nil {
		return fmt.Errorf("create message body: %w", err)
	}
	if _, err := io.WriteString(bodyPart, m.body); err != nil {
		return fmt.Errorf("write message body: %w", err)
	}

	if m.attachment != nil && m.attachment.withFile {
		if attachment == nil {
			return fmt.Errorf("attachment reader is required")
		}
		if err := writeAttachmentPart(multipartWriter, m.attachment, attachment); err != nil {
			return err
		}
	}

	if err := multipartWriter.Close(); err != nil {
		return fmt.Errorf("close MIME message: %w", err)
	}
	return nil
}

func writeAttachmentPart(w *multipart.Writer, attachment *Attach, source io.Reader) error {
	filename := filepath.Base(attachment.name)
	contentType := sanitizeHeaderValue(attachment.contentType)
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	header := make(textproto.MIMEHeader)
	header.Set("Content-Type", mime.FormatMediaType(contentType, map[string]string{"name": filename}))
	header.Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	header.Set("Content-Transfer-Encoding", "base64")
	part, err := w.CreatePart(header)
	if err != nil {
		return fmt.Errorf("create attachment part: %w", err)
	}

	lineWriter := &mimeBase64Writer{writer: part, width: 76}
	encoder := base64.NewEncoder(base64.StdEncoding, lineWriter)
	if _, err := io.Copy(encoder, source); err != nil {
		_ = encoder.Close()
		return fmt.Errorf("encode attachment: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return fmt.Errorf("finish attachment encoding: %w", err)
	}
	if err := lineWriter.Close(); err != nil {
		return fmt.Errorf("finish attachment line: %w", err)
	}
	return nil
}

// mimeBase64Writer wraps encoded base64 output at 76 characters without
// buffering the complete attachment.
type mimeBase64Writer struct {
	writer io.Writer
	width  int
	column int
}

func (w *mimeBase64Writer) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		if w.column == w.width {
			if _, err := io.WriteString(w.writer, "\r\n"); err != nil {
				return total, err
			}
			w.column = 0
		}
		remaining := w.width - w.column
		if remaining > len(p) {
			remaining = len(p)
		}
		n, err := w.writer.Write(p[:remaining])
		total += n
		w.column += n
		p = p[n:]
		if err != nil {
			return total, err
		}
		if n != remaining {
			return total, io.ErrShortWrite
		}
	}
	return total, nil
}

func (w *mimeBase64Writer) Close() error {
	if w.column == 0 {
		return nil
	}
	_, err := io.WriteString(w.writer, "\r\n")
	w.column = 0
	return err
}

// sanitizeHeaderValue strips CR/LF characters from a single header
// value so that an attacker controlling the config cannot inject
// additional SMTP commands or headers.
// sanitizeHeaderValue 从单个 header 值中删除 CR/LF 字符，
// 防止控制配置的攻击者注入额外 SMTP 命令或 header。
func sanitizeHeaderValue(v string) string {
	r := strings.NewReplacer("\r", "", "\n", "")
	return r.Replace(v)
}

// sanitizeHeaders applies sanitizeHeaderValue to every header value
// in place. It also trims trailing whitespace, which would otherwise
// cause some SMTP servers to reject the message.
// sanitizeHeaders 对每个 header 值原地应用 sanitizeHeaderValue，
// 同时删除尾部空白以避免部分 SMTP 服务器拒收。
func sanitizeHeaders(h map[string]string) {
	for k, v := range h {
		h[k] = strings.TrimRight(sanitizeHeaderValue(v), " \t")
	}
}

// buildRecipients combines To, CC, and BCC recipients into a single slice.
// 合并To、CC和BCC收件人到一个切片。
func buildRecipients(to, cc, bcc []string) []string {
	if len(to) == 0 && len(cc) == 0 && len(bcc) == 0 {
		return nil
	}

	recipients := make([]string, 0, len(to)+len(cc)+len(bcc))
	recipients = append(recipients, to...)
	recipients = append(recipients, cc...)
	recipients = append(recipients, bcc...)
	return recipients
}

// writeHeader writes MIME header fields to the writer.
// 将MIME头部字段写入 writer。
func writeHeader(w io.Writer, header map[string]string) error {
	keys := make([]string, 0, len(header))
	for key := range header {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if _, err := fmt.Fprintf(w, "%s: %s\r\n", key, header[key]); err != nil {
			return fmt.Errorf("write message header %s: %w", key, err)
		}
	}
	if _, err := io.WriteString(w, "\r\n"); err != nil {
		return fmt.Errorf("finish message headers: %w", err)
	}
	return nil
}
