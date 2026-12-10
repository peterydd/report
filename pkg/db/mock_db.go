/*
Package db - Mock database implementation for testing.
包 db - 用于测试的模拟数据库实现。

This file provides MockDB for unit testing without real database connections.
本文件提供 MockDB，用于在不建立真实数据库连接的情况下进行单元测试。
*/
package db

import (
	"context"
	"fmt"
	"sync"
)

// MockDB implements the DB interface for testing purposes.
// It allows setting predefined query results and simulating errors.
// MockDB 实现 DB 接口，用于测试目的。
// 它允许设置预定义的查询结果并模拟错误。
type MockDB struct {
	mu           sync.RWMutex
	queryResults map[string][][]interface{}
	queryStreams map[string][][]interface{}
	queryWait    map[string]<-chan struct{}
	streamWait   map[string]<-chan struct{}
	streamErrors map[string]string // per-query stream errors / 按查询的流式错误
	queryErrors  map[string]string // per-query errors / 按查询的错误
	streamPanics map[string]string // per-query panics / 按查询的 panic
	queryPanics  map[string]string // per-query panics / 按查询的 panic
	shouldError  bool              // global fallback error / 全局兜底错误
	errorMessage string
	connected    bool
	closed       bool
	queryCalled  map[string]int
	streamCalled map[string]int
}

// NewMockDB creates a new MockDB instance.
func NewMockDB() *MockDB {
	return &MockDB{
		queryResults: make(map[string][][]interface{}),
		queryStreams: make(map[string][][]interface{}),
		queryWait:    make(map[string]<-chan struct{}),
		streamWait:   make(map[string]<-chan struct{}),
		queryErrors:  make(map[string]string),
		streamErrors: make(map[string]string),
		queryPanics:  make(map[string]string),
		streamPanics: make(map[string]string),
		queryCalled:  make(map[string]int),
		streamCalled: make(map[string]int),
	}
}

// Connect simulates database connection.
// 模拟数据库连接。
func (m *MockDB) Connect(dataSourceName string, poolConfig *ConnPoolConfig) error {
	return m.ConnectContext(context.Background(), dataSourceName, poolConfig)
}

// ConnectContext simulates a cancellable database connection.
func (m *MockDB) ConnectContext(ctx context.Context, _ string, _ *ConnPoolConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.shouldError {
		return fmt.Errorf("mock connection error: %s", m.errorMessage)
	}
	m.connected = true
	return nil
}

// Query simulates a database query and returns predefined results.
// 模拟数据库查询并返回预定义结果。
func (m *MockDB) Query(query string, args ...interface{}) ([][]interface{}, error) {
	return m.QueryContext(context.Background(), query, args...)
}

// QueryContext simulates a cancellable database query.
func (m *MockDB) QueryContext(ctx context.Context, query string, _ ...interface{}) ([][]interface{}, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	panicMessage, shouldPanic := m.queryPanics[query]
	shouldError, errorMessage := m.shouldError, m.errorMessage
	queryError, hasQueryError := m.queryErrors[query]
	wait := m.queryWait[query]
	m.queryCalled[query]++
	results := m.queryResults[query]
	m.mu.Unlock()
	if shouldPanic {
		msg := panicMessage
		panic(msg)
	}
	if shouldError {
		return nil, fmt.Errorf("mock query error: %s", errorMessage)
	}
	if hasQueryError {
		return nil, fmt.Errorf("mock query error: %s", queryError)
	}
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return results, nil
}

// QueryStream simulates a streaming query.
// 模拟流式查询。
func (m *MockDB) QueryStream(query string, handler RowHandler, batchSize int) error {
	return m.QueryStreamContext(context.Background(), query, handler, batchSize)
}

// QueryStreamContext simulates a cancellable streaming query.
func (m *MockDB) QueryStreamContext(ctx context.Context, query string, handler RowHandler, _ int) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	panicMessage, shouldPanic := m.streamPanics[query]
	shouldError, errorMessage := m.shouldError, m.errorMessage
	streamError, hasStreamError := m.streamErrors[query]
	wait := m.streamWait[query]
	rows := append([][]interface{}(nil), m.queryStreams[query]...)
	m.streamCalled[query]++
	m.mu.Unlock()
	if shouldPanic {
		msg := panicMessage
		panic(msg)
	}
	if shouldError {
		return fmt.Errorf("mock stream query error: %s", errorMessage)
	}
	if hasStreamError {
		return fmt.Errorf("mock stream query error: %s", streamError)
	}
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := handler(row); err != nil {
			return err
		}
	}
	return nil
}

// Execute simulates executing a non-query statement.
// 模拟执行非查询语句。
func (m *MockDB) Execute(query string, args ...interface{}) error {
	return m.ExecuteContext(context.Background(), query, args...)
}

// ExecuteContext simulates a cancellable non-query statement.
func (m *MockDB) ExecuteContext(ctx context.Context, _ string, _ ...interface{}) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.shouldError {
		return fmt.Errorf("mock execute error: %s", m.errorMessage)
	}
	return nil
}

// Close simulates closing the database connection.
// 模拟关闭数据库连接。
func (m *MockDB) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.connected = false
	return nil
}

// SetQueryResult sets the predefined results for a query.
// 设置查询的预定义结果。
func (m *MockDB) SetQueryResult(query string, results [][]interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queryResults[query] = results
}

// SetStreamResult sets the predefined results for a streaming query.
// 设置流式查询的预定义结果。
func (m *MockDB) SetStreamResult(query string, rows [][]interface{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queryStreams[query] = append([][]interface{}(nil), rows...)
}

// SetQueryWait blocks the selected query until wait closes or its context ends.
func (m *MockDB) SetQueryWait(query string, wait <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queryWait[query] = wait
}

// SetStreamWait blocks the selected stream until wait closes or its context ends.
func (m *MockDB) SetStreamWait(query string, wait <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamWait[query] = wait
}

// SetQueryError registers a per-query error so Query() fails only for
// the given SQL without affecting other queries or Connect().
// SetQueryError 为指定 SQL 注册按查询错误，Query() 失败但不影响
// 其他查询和 Connect()。
func (m *MockDB) SetQueryError(query, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queryErrors[query] = message
}

// SetStreamError registers a per-query error for streaming queries so
// QueryStream() fails only for the given SQL.
// SetStreamError 为流式查询注册按查询错误，QueryStream() 失败但不影响
// 其他流式查询。
func (m *MockDB) SetStreamError(query, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamErrors[query] = message
}

// SetQueryPanic registers a per-query panic so Query() panics for the
// given SQL. Used to verify that callers recover gracefully.
// SetQueryPanic 为指定 SQL 注册按查询 panic，Query() 会 panic。
// 用于验证调用方是否正确恢复。
func (m *MockDB) SetQueryPanic(query, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.queryPanics[query] = message
}

// SetStreamPanic registers a per-query panic for streaming queries.
// SetStreamPanic 为流式查询注册按查询 panic。
func (m *MockDB) SetStreamPanic(query, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.streamPanics[query] = message
}

// SetError simulates an error condition.
// 模拟错误条件。
func (m *MockDB) SetError(message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shouldError = true
	m.errorMessage = message
}

// ClearError clears the simulated error condition.
func (m *MockDB) ClearError() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.shouldError = false
	m.errorMessage = ""
}

// IsConnected checks if the mock database is connected.
func (m *MockDB) IsConnected() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.connected
}

// IsClosed checks if the mock database is closed.
func (m *MockDB) IsClosed() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.closed
}

// GetQueryCount returns the number of times a query was called.
func (m *MockDB) GetQueryCount(query string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.queryCalled[query]
}

// GetStreamCount returns the number of times a streaming query was called.
func (m *MockDB) GetStreamCount(query string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.streamCalled[query]
}
