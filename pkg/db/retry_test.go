package db

import (
	"context"
	"errors"
	"net"
	"syscall"
	"testing"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
)

func TestIsRetryableError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "connection reset", err: &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}, want: true},
		{name: "mysql deadlock", err: &mysql.MySQLError{Number: 1213, Message: "deadlock"}, want: true},
		{name: "postgres serialization", err: &pq.Error{Code: "40001", Message: "serialization failure"}, want: true},
		{name: "mysql syntax error", err: &mysql.MySQLError{Number: 1064, Message: "syntax error"}, want: false},
		{name: "context canceled", err: context.Canceled, want: false},
		{name: "context deadline", err: context.DeadlineExceeded, want: false},
		{name: "ordinary error", err: errors.New("invalid query"), want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := IsRetryableError(test.err); got != test.want {
				t.Fatalf("IsRetryableError(%v) = %v; want %v", test.err, got, test.want)
			}
		})
	}
}
