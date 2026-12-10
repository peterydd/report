package app

import (
	"context"
	"net"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/peterydd/report/pkg/config"
	"github.com/peterydd/report/pkg/db"
)

type retryTestDB struct {
	*db.MockDB
	mu               sync.Mutex
	connectFailures  int
	queryFailures    int
	streamFailures   int
	queryAttempts    int
	connectAttempts  int
	streamAttempts   int
	partialStreamErr bool
}

func (d *retryTestDB) ConnectContext(ctx context.Context, source string, pool *db.ConnPoolConfig) error {
	d.mu.Lock()
	d.connectAttempts++
	if d.connectFailures > 0 {
		d.connectFailures--
		d.mu.Unlock()
		return retryTestNetworkError()
	}
	d.mu.Unlock()
	return d.MockDB.ConnectContext(ctx, source, pool)
}

func (d *retryTestDB) QueryContext(ctx context.Context, query string, args ...interface{}) ([][]interface{}, error) {
	d.mu.Lock()
	d.queryAttempts++
	if d.queryFailures > 0 {
		d.queryFailures--
		d.mu.Unlock()
		return nil, retryTestNetworkError()
	}
	d.mu.Unlock()
	return d.MockDB.QueryContext(ctx, query, args...)
}

func (d *retryTestDB) QueryStreamContext(ctx context.Context, query string, handler db.RowHandler, batchSize int) error {
	d.mu.Lock()
	d.streamAttempts++
	partialError := d.partialStreamErr
	d.partialStreamErr = false
	if d.streamFailures > 0 {
		d.streamFailures--
		d.mu.Unlock()
		return retryTestNetworkError()
	}
	d.mu.Unlock()
	if partialError {
		if err := handler([]interface{}{1, "partial"}); err != nil {
			return err
		}
		return retryTestNetworkError()
	}
	return d.MockDB.QueryStreamContext(ctx, query, handler, batchSize)
}

func retryTestNetworkError() error {
	return &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
}

func TestAppRetriesTransientConnectAndQueryErrors(t *testing.T) {
	resetTestState()
	conf := sampleConfig()
	conf.Database.RetryMaxAttempts = 3
	conf.Database.RetryInitialDelay = "1ms"
	conf.Database.RetryMaxDelay = "1ms"
	conf.Reports[0].Sheets = []*config.Sheet{{
		Name: "Orders", Sql: "SELECT orders", Column: "ID,Name",
	}}

	mockDB := db.NewMockDB()
	mockDB.SetQueryResult("SELECT orders", [][]interface{}{{1, "alice"}})
	flakyDB := &retryTestDB{MockDB: mockDB, connectFailures: 1, queryFailures: 1}
	deps, _, _, captured := buildDeps(t)
	deps.DB = flakyDB

	if err := NewAppWithDeps(conf, deps).Run(); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if flakyDB.connectAttempts != 2 {
		t.Fatalf("connect attempts = %d; want 2", flakyDB.connectAttempts)
	}
	if flakyDB.queryAttempts != 2 {
		t.Fatalf("query attempts = %d; want 2", flakyDB.queryAttempts)
	}
	if len(*captured) != 1 {
		t.Fatalf("workbook count = %d; want 1", len(*captured))
	}
}

func TestAppDoesNotRetryStreamingQueryAfterRowsWereWritten(t *testing.T) {
	resetTestState()
	conf := sampleConfig()
	conf.Database.RetryMaxAttempts = 4
	conf.Database.RetryInitialDelay = "1ms"
	conf.Database.RetryMaxDelay = "1ms"
	conf.Reports[0].Sheets = []*config.Sheet{{
		Name: "Orders", Sql: "SELECT orders", Column: "ID,Name", EnableStream: true,
	}}
	mockDB := db.NewMockDB()
	flakyDB := &retryTestDB{MockDB: mockDB, partialStreamErr: true}
	deps, _, _, captured := buildDeps(t)
	deps.DB = flakyDB

	if err := NewAppWithDeps(conf, deps).Run(); err == nil {
		t.Fatal("Run() error = nil; want streaming query failure")
	}
	if flakyDB.streamAttempts != 1 {
		t.Fatalf("stream attempts = %d; want 1 after a row was written", flakyDB.streamAttempts)
	}
	if len(*captured) != 0 {
		t.Fatalf("workbook count = %d; want 0", len(*captured))
	}
}

func TestAppRetriesStreamingQueryBeforeAnyRowsWereWritten(t *testing.T) {
	resetTestState()
	conf := sampleConfig()
	conf.Database.RetryMaxAttempts = 3
	conf.Database.RetryInitialDelay = "1ms"
	conf.Database.RetryMaxDelay = "1ms"
	conf.Reports[0].Sheets = []*config.Sheet{{
		Name: "Orders", Sql: "SELECT orders", Column: "ID,Name", EnableStream: true,
	}}
	mockDB := db.NewMockDB()
	mockDB.SetStreamResult("SELECT orders", [][]interface{}{{1, "alice"}})
	flakyDB := &retryTestDB{MockDB: mockDB, streamFailures: 1}
	deps, _, _, captured := buildDeps(t)
	deps.DB = flakyDB

	if err := NewAppWithDeps(conf, deps).Run(); err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if flakyDB.streamAttempts != 2 {
		t.Fatalf("stream attempts = %d; want 2", flakyDB.streamAttempts)
	}
	if len(*captured) != 1 {
		t.Fatalf("workbook count = %d; want 1", len(*captured))
	}
}

func TestAppDatabaseRetryStopsOnContextCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	policy := databaseRetryPolicy{maxAttempts: 3, initialDelay: time.Second, maxDelay: time.Second}
	var calls atomic.Int32
	done := make(chan error, 1)
	go func() {
		_, err := retryDatabaseCall(ctx, policy, "test", db.IsRetryableError, func() (struct{}, error) {
			calls.Add(1)
			return struct{}{}, retryTestNetworkError()
		})
		done <- err
	}()
	deadline := time.Now().Add(time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("retryDatabaseCall() error = %v; want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("retryDatabaseCall() did not stop after cancellation")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("call count = %d; want 1", got)
	}
}

func TestJitteredRetryDelayStaysWithinHalfAndFullBackoff(t *testing.T) {
	base := 123456789 * time.Nanosecond
	minimum := base / 2
	for range 1000 {
		got := jitteredRetryDelay(base)
		if got < minimum || got > base {
			t.Fatalf("jitteredRetryDelay(%s) = %s; want between %s and %s", base, got, minimum, base)
		}
	}
}

func TestJitteredRetryDelayHandlesNonPositiveValues(t *testing.T) {
	for _, delay := range []time.Duration{0, -time.Second} {
		if got := jitteredRetryDelay(delay); got != 0 {
			t.Errorf("jitteredRetryDelay(%s) = %s; want 0", delay, got)
		}
	}
	if got := jitteredRetryDelay(time.Nanosecond); got != time.Nanosecond {
		t.Errorf("jitteredRetryDelay(1ns) = %s; want 1ns", got)
	}
}
