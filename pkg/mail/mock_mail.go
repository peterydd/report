/*
Package mail - Mock email implementation for testing.
包 mail - 用于测试的模拟邮件实现。

This file provides MockMail for unit testing without sending real emails.
本文件提供 MockMail，用于在不发送真实邮件的情况下进行单元测试。
*/
package mail

import (
	"context"
	"fmt"
	"sync"
)

// MockMail implements the Mail interface for testing purposes.
// It records sent messages and allows simulating errors.
// MockMail 实现 Mail 接口，用于测试目的。
// 它记录已发送的邮件并允许模拟错误。
type MockMail struct {
	mu           sync.RWMutex
	sentMessages []*MockMessage
	shouldError  bool
	errorMessage string
	sendCalled   int
	sendWait     <-chan struct{}
}

// MockMessage represents a captured email message for testing.
// MockMessage 表示用于测试的已捕获邮件消息。
type MockMessage struct {
	From       string
	To         []string
	Subject    string
	Body       string
	Attachment string
}

// NewMockMail creates a new MockMail instance.
func NewMockMail() *MockMail {
	return &MockMail{
		sentMessages: make([]*MockMessage, 0),
	}
}

// Auth simulates SMTP authentication (no-op for mock).
func (m *MockMail) Auth() {
}

// Send simulates sending an email and records the message.
func (m *MockMail) Send(message *Message) error {
	return m.SendContext(context.Background(), message)
}

// SendContext simulates cancellable delivery and records the message.
func (m *MockMail) SendContext(ctx context.Context, message *Message) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if message == nil {
		return fmt.Errorf("message is required")
	}
	m.mu.Lock()
	m.sendCalled++
	shouldError, errorMessage := m.shouldError, m.errorMessage
	wait := m.sendWait
	m.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if shouldError {
		return fmt.Errorf("mock send error: %s", errorMessage)
	}
	captured := &MockMessage{
		From:    message.from,
		To:      append([]string(nil), message.to...),
		Subject: message.subject,
		Body:    message.body,
	}
	if message.attachment != nil {
		captured.Attachment = message.attachment.name
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sentMessages = append(m.sentMessages, &MockMessage{
		From:       captured.From,
		To:         captured.To,
		Subject:    captured.Subject,
		Body:       captured.Body,
		Attachment: captured.Attachment,
	})

	return nil
}

// SetError simulates an SMTP error condition.
func (m *MockMail) SetError(message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shouldError = true
	m.errorMessage = message
}

// ClearError clears the simulated error condition.
func (m *MockMail) ClearError() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shouldError = false
	m.errorMessage = ""
}

// GetSendCount returns the number of times Send was called.
func (m *MockMail) GetSendCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.sendCalled
}

// SetSendWait blocks delivery until wait closes or the context is canceled.
func (m *MockMail) SetSendWait(wait <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sendWait = wait
}

// GetSentMessages returns all captured messages.
func (m *MockMail) GetSentMessages() []*MockMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]*MockMessage(nil), m.sentMessages...)
}

// GetLastMessage returns the most recently sent message.
func (m *MockMail) GetLastMessage() *MockMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.sentMessages) == 0 {
		return nil
	}
	return m.sentMessages[len(m.sentMessages)-1]
}
