package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const pingFailureDriverName = "report-test-ping-failure"

var pingFailureClosed atomic.Bool

type pingFailureDriver struct{}

func (pingFailureDriver) Open(string) (driver.Conn, error) { return pingFailureConn{}, nil }

type pingFailureConn struct{}

func (pingFailureConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare is not supported")
}

func (pingFailureConn) Close() error {
	pingFailureClosed.Store(true)
	return nil
}

func (pingFailureConn) Begin() (driver.Tx, error) {
	return nil, errors.New("transactions are not supported")
}

func (pingFailureConn) Ping(context.Context) error { return errors.New("ping failed") }

func init() {
	sql.Register(pingFailureDriverName, pingFailureDriver{})
}

func TestOpenConnectionClosesAfterPingFailure(t *testing.T) {
	pingFailureClosed.Store(false)
	conn, err := openConnection(pingFailureDriverName, "unused", nil)
	if err == nil {
		t.Fatal("openConnection() error = nil; want ping failure")
	}
	if conn != nil {
		t.Fatal("openConnection() returned a connection after ping failure")
	}
	if !strings.Contains(err.Error(), "ping "+pingFailureDriverName+" database") {
		t.Fatalf("openConnection() error = %q; want driver context", err)
	}
	if !pingFailureClosed.Load() {
		t.Fatal("failed connection was not closed")
	}
}

func execute(factory DBFactory, dataSourceName string) (resultErr error) {
	db := factory.Create()
	poolConfig := &ConnPoolConfig{
		MaxOpenConns:    10,
		MaxIdleConns:    5,
		ConnMaxLifetime: 3 * time.Minute,
	}
	if err := db.Connect(dataSourceName, poolConfig); err != nil {
		return err
	}
	defer func() {
		if closeErr := db.Close(); closeErr != nil {
			resultErr = errors.Join(resultErr, closeErr)
		}
	}()

	if err := db.Execute("DROP TABLE IF EXISTS test"); err != nil {
		return err
	}

	if err := db.Execute("CREATE TABLE IF NOT EXISTS test (id int) engine=Memory"); err != nil {
		return err
	}

	if err := db.Execute("INSERT INTO test (id) VALUES (1)"); err != nil {
		return err
	}

	if _, err := db.Query("SELECT id FROM test"); err != nil {
		return err
	}

	return nil
}

// TestDB is an integration test that requires a real ClickHouse instance.
// Run with: REPORT_INTEGRATION=1 go test -run TestDB ./pkg/db
func TestDB(t *testing.T) {
	if os.Getenv("REPORT_INTEGRATION") == "" {
		t.Skip("skipping integration test: set REPORT_INTEGRATION=1 to run against a real database")
	}
	//factory = MysqlDBFactory{}
	//if err := execute(factory, "test:password@tcp(localhost:3306)/test"); err != nil {
	//	t.Fatal("error with factory method pattern:", err)
	//}
	//
	//factory = OracleDBFactory{}
	//if err := execute(factory, "oracle://test:password@127.0.0.1:1521/FREEPDB1"); err != nil {
	//	t.Fatal("error with factory method pattern", err)
	//}
	//
	//factory = PostgreSQLDBFactory{}
	//if err := execute(factory, "postgres://test:password@127.0.0.1:5432/test?sslmode=disable"); err != nil {
	//	t.Fatal("error with factory method pattern", err)
	//}

	factory := ClickHouseDBFactory{}
	if err := execute(factory, "clickhouse://test:password@127.0.0.1:9000/test?dial_timeout=200ms&max_execution_time=60"); err != nil {
		t.Fatal("error with factory method pattern:", err)
	}
}

//func TestDBError(t *testing.T) {
//	//var (
//	//	factory DBFactory
//	//)
//
//	//factory = MysqlDBFactory{}
//	//if err := execute(factory, "test1:password@tcp(localhost:3306)/test"); err == nil {
//	//	t.Fatal("error with factory method pattern:", err)
//	//}
//	//
//	//factory = OracleDBFactory{}
//	//if err := execute(factory, "oracle://test1:password@127.0.0.1:1521/FREEPDB1"); err == nil {
//	//	t.Fatal("error with factory method pattern", err)
//	//}
//	//
//	//factory = PostgreSQLDBFactory{}
//	//if err := execute(factory, "postgres://test1:password@127.0.0.1:5432/test?sslmode=disable"); err == nil {
//	//	t.Fatal("error with factory method pattern", err)
//	//}
//
//	//factory = ClickHouseDBFactory{}
//	//if err := execute(factory, "clickhouse://test1:password@127.0.0.1:9000/test?dial_timeout=200ms&max_execution_time=60"); err != nil {
//	//	t.Fatal("error with factory method pattern", err)
//	//}
//}
