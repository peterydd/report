package db

import (
	"context"
	"database/sql/driver"
	"errors"
	"net"
	"syscall"

	mysql "github.com/go-sql-driver/mysql"
	"github.com/lib/pq"
)

// IsRetryableError reports whether a database operation may succeed if it is
// attempted again. Cancellation and permanent SQL/configuration errors are
// deliberately excluded.
func IsRetryableError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if errors.Is(err, driver.ErrBadConn) {
		return true
	}

	var networkErr net.Error
	if errors.As(err, &networkErr) && (networkErr.Timeout() || networkErr.Temporary()) {
		return true
	}
	for _, target := range []error{
		syscall.ECONNRESET,
		syscall.ECONNREFUSED,
		syscall.ECONNABORTED,
		syscall.EPIPE,
		syscall.ETIMEDOUT,
		syscall.ENETUNREACH,
		syscall.EHOSTUNREACH,
	} {
		if errors.Is(err, target) {
			return true
		}
	}

	var mysqlErr *mysql.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1040, // too many connections
			1205,                         // lock wait timeout
			1213,                         // deadlock
			2002, 2003, 2006, 2013, 2055: // connection failures
			return true
		}
	}

	var postgresErr *pq.Error
	if errors.As(err, &postgresErr) {
		code := string(postgresErr.Code)
		return len(code) >= 2 && (code[:2] == "08" || code[:2] == "40" || code == "57P01" || code == "57P02" || code == "57P03")
	}
	return false
}
