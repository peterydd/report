/*
Package app - Main application entry point and orchestration.
包 app - 应用程序入口点和编排逻辑。

This package provides the main application logic for:
- Database connection management
- Report generation with Excel files
- Email sending with attachments
- Concurrent sheet processing

Features / 功能特性:
- Parallel sheet query execution / 并行工作表查询执行
- Streaming query support / 流式查询支持
- Connection pool management / 连接池管理
- Error resilience / 错误恢复能力
*/
package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/peterydd/report/pkg/config"
	"github.com/peterydd/report/pkg/db"
	"github.com/peterydd/report/pkg/excel"
	"github.com/peterydd/report/pkg/mail"
)

// maxConcurrentSheets caps the number of sheets that may query the database
// at the same time to avoid exhausting the connection pool.
// maxConcurrentSheets 限制同时查询数据库的工作表数量，避免耗尽连接池。
const maxConcurrentSheets = 8

var datePlaceholderPattern = regexp.MustCompile(`\{\{last_month:([^{}]+)\}\}`)

var customDateTokens = strings.NewReplacer(
	"YYYY", "2006", "YY", "06",
	"MM", "01", "DD", "02",
	"HH", "15", "mm", "04", "ss", "05",
)

func formatDate(value time.Time, format string) string {
	return value.Format(customDateTokens.Replace(format))
}

func renderDatePlaceholders(value string, now time.Time) string {
	return datePlaceholderPattern.ReplaceAllStringFunc(value, func(placeholder string) string {
		parts := datePlaceholderPattern.FindStringSubmatch(placeholder)
		lastMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).AddDate(0, -1, 0)
		return formatDate(lastMonth, parts[1])
	})
}

type databaseRetryPolicy struct {
	maxAttempts  int
	initialDelay time.Duration
	maxDelay     time.Duration
}

func newDatabaseRetryPolicy(database *config.Database) databaseRetryPolicy {
	policy := databaseRetryPolicy{
		maxAttempts:  database.RetryMaxAttempts,
		initialDelay: parseDuration(database.RetryInitialDelay, 250*time.Millisecond),
		maxDelay:     parseDuration(database.RetryMaxDelay, 2*time.Second),
	}
	if policy.maxAttempts < 1 {
		policy.maxAttempts = 1
	}
	if policy.maxDelay < policy.initialDelay {
		policy.maxDelay = policy.initialDelay
	}
	return policy
}

func retryDatabaseCall[T any](ctx context.Context, policy databaseRetryPolicy, operation string, retryable func(error) bool, call func() (T, error)) (T, error) {
	var zero T
	delay := policy.initialDelay
	for attempt := 1; attempt <= policy.maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		value, err := call()
		if err == nil {
			return value, nil
		}
		if attempt == policy.maxAttempts || !retryable(err) {
			return zero, fmt.Errorf("database %s failed after %d attempt(s): %w", operation, attempt, err)
		}
		retryDelay := jitteredRetryDelay(delay)
		log.Printf("database %s failed transiently (attempt %d/%d): %v; retrying in %s", operation, attempt, policy.maxAttempts, err, retryDelay)
		timer := time.NewTimer(retryDelay)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return zero, ctx.Err()
		case <-timer.C:
		}
		if delay < policy.maxDelay {
			if delay > policy.maxDelay/2 {
				delay = policy.maxDelay
			} else {
				delay *= 2
			}
		}
	}
	return zero, fmt.Errorf("database %s failed without an error", operation)
}

// jitteredRetryDelay returns a randomized delay between half and all of the
// exponential backoff interval to spread concurrent retries over time.
func jitteredRetryDelay(delay time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	if delay == time.Nanosecond {
		return delay
	}
	minimum := delay / 2
	span := int64(delay-minimum) + 1
	return minimum + time.Duration(rand.Int64N(span))
}

// parseDuration parses a duration string, returning default value if empty or invalid.
// 解析时间字符串，如果为空或无效则返回默认值。
func parseDuration(s string, defaultVal time.Duration) time.Duration {
	if s == "" {
		return defaultVal
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return defaultVal
	}
	return d
}

func resolveWorkbookName(workbook *config.WorkBook, now time.Time) (string, error) {
	date := datePlaceholderPattern.ReplaceAllStringFunc(workbook.DateFormat, func(placeholder string) string {
		parts := datePlaceholderPattern.FindStringSubmatch(placeholder)
		lastMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()).AddDate(0, -1, 0)
		return formatDate(lastMonth, parts[1])
	})
	if date == workbook.DateFormat {
		date = formatDate(now, workbook.DateFormat)
	}
	name := workbook.Prefix + date + workbook.Suffix
	switch workbook.EffectiveExistingFilePolicy() {
	case config.ExistingFilePolicyOverwrite:
		return name, nil
	case config.ExistingFilePolicyError:
		exists, err := workbookExists(name)
		if err != nil {
			return "", err
		}
		if exists {
			return "", fmt.Errorf("workbook %s already exists", name)
		}
		return name, nil
	case config.ExistingFilePolicyTimestamp:
		exists, err := workbookExists(name)
		if err != nil {
			return "", err
		}
		if !exists {
			return name, nil
		}
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		stamp := now.Format("20060102_150405.000000000")
		for sequence := 0; ; sequence++ {
			candidate := fmt.Sprintf("%s_%s%s", stem, stamp, ext)
			if sequence > 0 {
				candidate = fmt.Sprintf("%s_%s_%d%s", stem, stamp, sequence, ext)
			}
			exists, err = workbookExists(candidate)
			if err != nil {
				return "", err
			}
			if !exists {
				return candidate, nil
			}
		}
	default:
		return "", fmt.Errorf("unsupported existing file policy %q", workbook.EffectiveExistingFilePolicy())
	}
}

func workbookExists(name string) (bool, error) {
	_, err := os.Stat(name)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("inspect workbook %s: %w", name, err)
}

// App represents the main application structure.
// 应用程序主结构体。
type App struct {
	*config.Config
	// Deps holds optional injected collaborators. When nil, Run() wires
	// production DB / mail / Excel implementations derived from Config.
	// Deps 保存可选的注入协作者。nil 时 Run() 使用从 Config 派生的
	// 生产 DB / 邮件 / Excel 实现。
	Deps *ReportDeps
}

// NewApp creates a new application instance by loading configuration.
// 创建应用程序实例并加载配置。
func NewApp() *App {
	conf, err := config.NewConfig()
	if err != nil {
		log.Fatalf("failed to load configuration: %v", err)
	}
	log.Printf("configuration loaded successfully")
	return &App{Config: conf}
}

// NewAppWithDeps creates an App with explicit injected collaborators.
// The caller is responsible for loading configuration. Use this constructor
// from tests to substitute mocks; production code should keep using NewApp.
// NewAppWithDeps 构造注入协作者显式的 App。配置由调用方加载。
// 测试用此构造函数替换 Mock；生产代码应继续使用 NewApp。
func NewAppWithDeps(conf *config.Config, deps *ReportDeps) *App {
	return &App{Config: conf, Deps: deps}
}

// Run executes the report generation and email sending workflow.
// 执行报表生成和邮件发送流程。
func (a *App) Run() error {
	return a.RunContext(context.Background())
}

// RunContext executes the workflow with cancellation and deadline support.
func (a *App) RunContext(ctx context.Context) (retErr error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	runTime := time.Now()
	if a == nil || a.Config == nil {
		return fmt.Errorf("application configuration is incomplete")
	}
	conf := a.Clone()
	if conf.Database == nil || conf.Smtp == nil {
		return fmt.Errorf("application configuration is incomplete")
	}
	deps, err := a.resolveDeps(conf)
	if err != nil {
		return err
	}
	if deps == nil || deps.DB == nil || deps.MailFactory == nil || deps.NewWorkbook == nil {
		return fmt.Errorf("application dependencies are incomplete")
	}
	retryPolicy := newDatabaseRetryPolicy(conf.Database)

	// Configure connection pool
	poolConfig := &db.ConnPoolConfig{
		MaxOpenConns:    conf.Database.MaxOpenConns,
		MaxIdleConns:    conf.Database.MaxIdleConns,
		ConnMaxLifetime: parseDuration(conf.Database.ConnMaxLifetime, 3*time.Minute),
	}
	// Apply default values if not configured
	if poolConfig.MaxOpenConns == 0 {
		poolConfig.MaxOpenConns = 25
	}
	if poolConfig.MaxIdleConns == 0 {
		poolConfig.MaxIdleConns = 5
	}

	// Establish database connection
	if _, err := retryDatabaseCall(ctx, retryPolicy, "connection", db.IsRetryableError, func() (struct{}, error) {
		return struct{}{}, deps.DB.ConnectContext(ctx, conf.Database.Source, poolConfig)
	}); err != nil {
		return err
	}
	defer func() {
		if closeErr := deps.DB.Close(); closeErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("close database: %w", closeErr))
		}
	}()
	var runErrors []error
	var cleanupMu sync.Mutex
	var streamedSheets []*excel.Sheet
	defer func() {
		cleanupMu.Lock()
		defer cleanupMu.Unlock()
		for _, sheet := range streamedSheets {
			sheet.Cleanup()
		}
	}()

	// Process each report configuration
	for reportIndex, rp := range conf.Reports {
		if err := ctx.Err(); err != nil {
			runErrors = append(runErrors, err)
			break
		}
		if rp == nil {
			runErrors = append(runErrors, fmt.Errorf("report[%d] is nil", reportIndex))
			continue
		}
		reportName := rp.Name
		if rp.WorkBook == nil {
			runErrors = append(runErrors, fmt.Errorf("report %s has no workbook configuration", reportName))
			continue
		}
		if rp.Message == nil {
			runErrors = append(runErrors, fmt.Errorf("report %s has no message configuration", reportName))
			continue
		}
		// Guard against the (test-only) case where a report has zero
		// sheets: the semaphore below is unbuffered when its capacity
		// is zero, which would deadlock the loop. NewAppWithDeps
		// bypasses Config.Validate so we cannot rely on it here.
		if len(rp.Sheets) == 0 {
			log.Printf("report %s skipped: no sheets configured", reportName)
			runErrors = append(runErrors, fmt.Errorf("report %s has no sheets", reportName))
			continue
		}
		sts := make([]*excel.Sheet, 0, len(rp.Sheets))

		var wg sync.WaitGroup
		type sheetResult struct {
			sheet *excel.Sheet
			err   error
		}
		// Each goroutine owns one result slot. Waiting on wg before reading
		// provides the required happens-before edge while preserving the
		// exact sheet order from the configuration.
		sheetResults := make([]sheetResult, len(rp.Sheets))
		concurrency := len(rp.Sheets)
		if concurrency > maxConcurrentSheets {
			concurrency = maxConcurrentSheets
		}
		sem := make(chan struct{}, concurrency)

		// Process sheets concurrently (capped by maxConcurrentSheets)
		for sheetIndex, st := range rp.Sheets {
			if err := ctx.Err(); err != nil {
				sheetResults[sheetIndex].err = err
				continue
			}
			if st == nil {
				sheetResults[sheetIndex].err = fmt.Errorf("report %s sheet[%d] is nil", reportName, sheetIndex)
				continue
			}
			wg.Add(1)
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				wg.Done()
				sheetResults[sheetIndex].err = ctx.Err()
				continue
			}
			go func(index int, sheetConfig *config.Sheet) {
				defer wg.Done()
				defer func() { <-sem }()
				result := &sheetResults[index]
				// Recover from panics so one bad sheet cannot deadlock
				// the WaitGroup and stall the report
				// loop. The panic is logged and the sheet is dropped.
				defer func() {
					if r := recover(); r != nil {
						log.Printf("sheet %s panicked: %v", sheetConfig.Name, r)
						result.err = fmt.Errorf("report %s sheet %s panicked: %v", reportName, sheetConfig.Name, r)
					}
				}()
				var sheet *excel.Sheet

				if sheetConfig.EnableStream {
					log.Printf("sheet %s using streaming mode, batch size: %d", sheetConfig.Name, sheetConfig.BatchSize)
					streamSheet := excel.SetSheetStream(sheetConfig.Name, sheetConfig.Sql, sheetConfig.Column, sheetConfig.IsSum, sheetConfig.SumBeginColumn, sheetConfig.BatchSize)
					cleanupMu.Lock()
					streamedSheets = append(streamedSheets, streamSheet)
					cleanupMu.Unlock()

					rowCount := 0
					_, err := retryDatabaseCall(ctx, retryPolicy, "stream query for sheet "+sheetConfig.Name, func(err error) bool {
						return rowCount == 0 && db.IsRetryableError(err)
					}, func() (struct{}, error) {
						rowCount = 0
						err := deps.DB.QueryStreamContext(ctx, sheetConfig.Sql, func(row []interface{}) error {
							if err := ctx.Err(); err != nil {
								return err
							}
							if err := streamSheet.AppendRow(row); err != nil {
								return err
							}
							rowCount++
							return nil
						}, sheetConfig.BatchSize)
						return struct{}{}, err
					})

					if err != nil {
						log.Printf("sheet %s streaming query failed: %v", sheetConfig.Name, err)
						result.err = fmt.Errorf("report %s sheet %s streaming query: %w", reportName, sheetConfig.Name, err)
						return
					}
					log.Printf("sheet %s streaming query completed, %d rows processed", sheetConfig.Name, rowCount)
					sheet = streamSheet
				} else {
					data, err := retryDatabaseCall(ctx, retryPolicy, "query for sheet "+sheetConfig.Name, db.IsRetryableError, func() ([][]interface{}, error) {
						return deps.DB.QueryContext(ctx, sheetConfig.Sql)
					})
					if err != nil {
						log.Printf("sheet %s query failed: %v", sheetConfig.Name, err)
						result.err = fmt.Errorf("report %s sheet %s query: %w", reportName, sheetConfig.Name, err)
						return
					}
					log.Printf("sheet %s query completed, %d rows fetched", sheetConfig.Name, len(data))
					sheet = excel.SetSheet(sheetConfig.Name, sheetConfig.Sql, sheetConfig.Column, sheetConfig.IsSum, sheetConfig.SumBeginColumn, data)
				}

				result.sheet = sheet
			}(sheetIndex, st)
		}

		// Wait for all sheet processing to complete
		wg.Wait()

		// Collect processed sheets in configuration order, regardless of the
		// order in which concurrent queries completed.
		var sheetErrors []error
		for _, result := range sheetResults {
			if result.err != nil {
				sheetErrors = append(sheetErrors, result.err)
			}
			if result.sheet != nil {
				sts = append(sts, result.sheet)
			}
		}
		if err := ctx.Err(); err != nil {
			// Query implementations commonly wrap ctx.Err(). Keep unrelated
			// sheet failures, but report the terminal cancellation only once.
			for _, sheetErr := range sheetErrors {
				if !errors.Is(sheetErr, context.Canceled) && !errors.Is(sheetErr, context.DeadlineExceeded) {
					runErrors = append(runErrors, sheetErr)
				}
			}
			runErrors = append(runErrors, err)
			break
		}

		// Skip the report entirely if no sheet produced any data; sending
		// an empty workbook is rarely useful and often indicates a
		// configuration error that should surface in logs.
		if len(sts) == 0 {
			log.Printf("report %s skipped: all %d sheet(s) failed to produce data", reportName, len(rp.Sheets))
			if len(sheetErrors) == 0 {
				runErrors = append(runErrors, fmt.Errorf("report %s produced no sheets", reportName))
			} else {
				runErrors = append(runErrors, errors.Join(sheetErrors...))
			}
			continue
		}
		if len(sheetErrors) > 0 {
			runErrors = append(runErrors, errors.Join(sheetErrors...))
			if rp.EffectivePartialFailurePolicy() == config.PartialFailurePolicySkip {
				log.Printf("report %s skipped: %d sheet(s) failed", reportName, len(sheetErrors))
				continue
			}
		}
		if err := ctx.Err(); err != nil {
			runErrors = append(runErrors, err)
			break
		}

		// Generate Excel workbook
		bookName, err := resolveWorkbookName(rp.WorkBook, runTime)
		if err != nil {
			runErrors = append(runErrors, fmt.Errorf("report %s workbook name: %w", reportName, err))
			continue
		}
		sp := deps.NewWorkbook(bookName, sts)
		if sp == nil {
			runErrors = append(runErrors, fmt.Errorf("report %s workbook factory returned nil", reportName))
			continue
		}
		if err := sp.Create(); err != nil {
			log.Printf("report %s generation failed: %v", bookName, err)
			runErrors = append(runErrors, fmt.Errorf("report %s workbook generation: %w", reportName, err))
			continue
		}
		log.Printf("report %s generated successfully", bookName)
		if err := ctx.Err(); err != nil {
			runErrors = append(runErrors, err)
			break
		}

		// Send email with attachment
		attachment := mail.SetAttach(bookName, "", false)
		if rp.Message.Attachment != nil {
			attachment = mail.SetAttach(bookName, rp.Message.Attachment.ContentType, rp.Message.Attachment.WithFile)
		}
		message := mail.SetMessage(rp.Message.From, rp.Message.To, rp.Message.Cc, rp.Message.Bcc, renderDatePlaceholders(rp.Message.Subject, runTime), renderDatePlaceholders(rp.Message.Body, runTime), rp.Message.ContentType, attachment)
		sm := deps.MailFactory(conf.Smtp.Host, conf.Smtp.Port, conf.Smtp.Username, conf.Smtp.Password, conf.Smtp.InsecureSkipVerify, parseDuration(conf.Smtp.Timeout, 30*time.Second))
		if sm == nil {
			runErrors = append(runErrors, fmt.Errorf("report %s mail factory returned nil", reportName))
			continue
		}
		if err := sm.SendContext(ctx, message); err != nil {
			log.Printf("email %s sending failed: %v", rp.Message.Subject, err)
			runErrors = append(runErrors, fmt.Errorf("report %s email %q: %w", reportName, rp.Message.Subject, err))
			continue
		}
		log.Printf("email %s sent successfully", rp.Message.Subject)
	}
	return errors.Join(runErrors...)
}

// resolveDeps returns the injected ReportDeps or builds the production
// implementation derived from the loaded configuration.
// resolveDeps 返回注入的 ReportDeps；若未注入则基于已加载配置构造
// 生产实现。
func (a *App) resolveDeps(conf *config.Config) (*ReportDeps, error) {
	if a.Deps != nil {
		return a.Deps, nil
	}
	dbType := db.ParseDBType(conf.Database.Driver)
	if dbType == -1 {
		return nil, fmt.Errorf("unsupported database driver: %s", conf.Database.Driver)
	}
	return &ReportDeps{
		DB:          db.NewDB(dbType),
		MailFactory: realMailFactory,
		NewWorkbook: defaultWorkbookFactory,
	}, nil
}

// realMailFactory adapts mail.NewSendMail (which returns *SendMail) to the
// MailFactory port signature returning the mail.Mail interface.
// realMailFactory 将 mail.NewSendMail（返回 *SendMail）适配为返回
// mail.Mail 接口的 MailFactory。
func realMailFactory(host, port, username, password string, insecureSkipVerify bool, timeout time.Duration) mail.Mail {
	return mail.NewSendMail(host, port, username, password, insecureSkipVerify, timeout)
}

// defaultWorkbookFactory wraps excel.NewSpreadSheet behind the
// SpreadSheetCreator port. Centralised here so tests only need to mock once.
// defaultWorkbookFactory 将 excel.NewSpreadSheet 包装到 SpreadSheetCreator
// 端口之后，集中在此处让测试只需 mock 一次。
func defaultWorkbookFactory(name string, sheets []*excel.Sheet) SpreadSheetCreator {
	return excel.NewSpreadSheet(name, sheets)
}

// Start is an alias for Run() for backward compatibility.
// Run()的别名，保持向后兼容。
func (a *App) Start() error {
	return a.Run()
}
