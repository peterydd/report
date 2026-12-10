package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/davecgh/go-spew/spew"
)

func TestNewConfig(t *testing.T) {
	if _, err := os.Stat("config.yaml"); err != nil {
		t.Skip("skipping: config.yaml not present in test working directory")
	}
	conf, err := NewConfig()
	if err != nil {
		spew.Dump(err)
	}
	spew.Dump(conf)
}

func TestConfigValidate(t *testing.T) {
	tests := []struct {
		name    string
		config  *Config
		wantErr bool
	}{
		{
			name: "完整配置",
			config: &Config{
				Database: &database{
					Driver: "mysql",
					Source: "user:pass@tcp(localhost:3306)/db",
				},
				Smtp: &smtp{
					Host:     "smtp.example.com",
					Port:     "587",
					Username: "test@example.com",
					Password: "password",
				},
				Reports: []*reports{
					{
						Name:     "测试报表",
						WorkBook: &workBook{Prefix: "report_", DateFormat: "20060102", Suffix: ".xlsx"},
						Sheets: []*sheet{
							{
								Name:   "Sheet1",
								Sql:    "SELECT * FROM test",
								Column: "col1,col2",
							},
						},
						Message: &message{
							From:    "from@example.com",
							To:      []string{"to@example.com"},
							Subject: "测试",
							Body:    "测试内容",
						},
					},
				},
			},
			wantErr: false,
		},
		{
			name: "缺少database配置",
			config: &Config{
				Database: nil,
				Smtp: &smtp{
					Host:     "smtp.example.com",
					Port:     "587",
					Username: "test@example.com",
					Password: "password",
				},
				Reports: []*reports{{}},
			},
			wantErr: true,
		},
		{
			name: "缺少database.driver",
			config: &Config{
				Database: &database{
					Driver: "",
					Source: "user:pass@tcp(localhost:3306)/db",
				},
				Smtp: &smtp{
					Host:     "smtp.example.com",
					Port:     "587",
					Username: "test@example.com",
					Password: "password",
				},
				Reports: []*reports{{}},
			},
			wantErr: true,
		},
		{
			name: "缺少database.source",
			config: &Config{
				Database: &database{
					Driver: "mysql",
					Source: "",
				},
				Smtp: &smtp{
					Host:     "smtp.example.com",
					Port:     "587",
					Username: "test@example.com",
					Password: "password",
				},
				Reports: []*reports{{}},
			},
			wantErr: true,
		},
		{
			name: "缺少smtp配置",
			config: &Config{
				Database: &database{
					Driver: "mysql",
					Source: "user:pass@tcp(localhost:3306)/db",
				},
				Smtp:    nil,
				Reports: []*reports{{}},
			},
			wantErr: true,
		},
		{
			name: "缺少smtp.host",
			config: &Config{
				Database: &database{
					Driver: "mysql",
					Source: "user:pass@tcp(localhost:3306)/db",
				},
				Smtp: &smtp{
					Host:     "",
					Port:     "587",
					Username: "test@example.com",
					Password: "password",
				},
				Reports: []*reports{{}},
			},
			wantErr: true,
		},
		{
			name: "缺少reports配置",
			config: &Config{
				Database: &database{
					Driver: "mysql",
					Source: "user:pass@tcp(localhost:3306)/db",
				},
				Smtp: &smtp{
					Host:     "smtp.example.com",
					Port:     "587",
					Username: "test@example.com",
					Password: "password",
				},
				Reports: []*reports{},
			},
			wantErr: true,
		},
		{
			name: "缺少report.name",
			config: &Config{
				Database: &database{
					Driver: "mysql",
					Source: "user:pass@tcp(localhost:3306)/db",
				},
				Smtp: &smtp{
					Host:     "smtp.example.com",
					Port:     "587",
					Username: "test@example.com",
					Password: "password",
				},
				Reports: []*reports{
					{
						Name: "",
						Sheets: []*sheet{
							{Name: "Sheet1", Sql: "SELECT *", Column: "col1"},
						},
						Message: &message{
							From:    "from@example.com",
							To:      []string{"to@example.com"},
							Subject: "测试",
						},
					},
				},
			},
			wantErr: true,
		},
		{
			name: "缺少report.sheets",
			config: &Config{
				Database: &database{
					Driver: "mysql",
					Source: "user:pass@tcp(localhost:3306)/db",
				},
				Smtp: &smtp{
					Host:     "smtp.example.com",
					Port:     "587",
					Username: "test@example.com",
					Password: "password",
				},
				Reports: []*reports{
					{
						Name:   "测试报表",
						Sheets: []*sheet{},
						Message: &message{
							From:    "from@example.com",
							To:      []string{"to@example.com"},
							Subject: "测试",
						},
					},
				},
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestConfigValidate_WorkBookPathTraversal ensures workbook prefix
// and suffix cannot smuggle path separators or parent-directory
// references that would let the attachment reader escape the working
// directory.
// TestConfigValidate_WorkBookPathTraversal 确保 workbook 前缀与后缀
// 不能夹带路径分隔符或父目录引用，从而阻止附件读取器逃逸工作目录。
func TestConfigValidate_DatabaseRetryPolicy(t *testing.T) {
	newConfig := func() *Config {
		return &Config{
			Database: &Database{Driver: "mysql", Source: "x"},
			Smtp:     &Smtp{Host: "smtp.example.com", Port: "25", Username: "u", Password: "p"},
			Reports: []*Reports{{
				Name:     "report",
				WorkBook: &WorkBook{Prefix: "r_", DateFormat: "20060102", Suffix: ".xlsx"},
				Sheets:   []*Sheet{{Name: "sheet", Sql: "SELECT 1", Column: "value"}},
				Message:  &Message{From: "from@example.com", To: []string{"to@example.com"}, Subject: "subject"},
			}},
		}
	}
	tests := []struct {
		name    string
		setup   func(*Database)
		wantErr bool
	}{
		{name: "defaults valid", setup: func(*Database) {}},
		{name: "custom policy valid", setup: func(d *Database) {
			d.RetryMaxAttempts = 3
			d.RetryInitialDelay = "100ms"
			d.RetryMaxDelay = "1s"
		}},
		{name: "attempts capped", setup: func(d *Database) { d.RetryMaxAttempts = 11 }, wantErr: true},
		{name: "invalid initial delay", setup: func(d *Database) { d.RetryInitialDelay = "soon" }, wantErr: true},
		{name: "max delay below initial", setup: func(d *Database) {
			d.RetryInitialDelay = "500ms"
			d.RetryMaxDelay = "100ms"
		}, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			conf := newConfig()
			test.setup(conf.Database)
			if err := conf.Validate(); (err != nil) != test.wantErr {
				t.Fatalf("Validate() error = %v; wantErr %v", err, test.wantErr)
			}
		})
	}
}

func TestConfigValidate_WorkBookPathTraversal(t *testing.T) {
	base := func() *Config {
		return &Config{
			Database: &database{Driver: "mysql", Source: "x"},
			Smtp: &smtp{
				Host: "h", Port: "25", Username: "u", Password: "p",
			},
			Reports: []*reports{
				{
					Name: "r",
					WorkBook: &workBook{
						Prefix:     "ok_",
						DateFormat: "20060102",
						Suffix:     ".xlsx",
					},
					Sheets: []*sheet{{Name: "S", Sql: "SELECT 1", Column: "c"}},
					Message: &message{
						From:    "f@x",
						To:      []string{"t@x"},
						Subject: "s",
					},
				},
			},
		}
	}

	tests := []struct {
		name    string
		mutate  func(c *Config)
		wantErr bool
	}{
		{"valid prefix/suffix", func(*Config) {}, false},
		{"slash in prefix", func(c *Config) { c.Reports[0].WorkBook.Prefix = "../" }, true},
		{"backslash in prefix", func(c *Config) { c.Reports[0].WorkBook.Prefix = `..\` }, true},
		{"absolute path in suffix", func(c *Config) { c.Reports[0].WorkBook.Suffix = "/etc/passwd" }, true},
		{"parent reference in suffix", func(c *Config) { c.Reports[0].WorkBook.Suffix = "..xlsx" }, true},
		{"empty prefix and suffix allowed", func(c *Config) {
			c.Reports[0].WorkBook.Prefix = ""
			c.Reports[0].WorkBook.Suffix = ""
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := base()
			tt.mutate(c)
			err := c.Validate()
			if (err != nil) != tt.wantErr {
				t.Errorf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

// TestNewConfigFromPath_EnvOverridesSMTP ensures REPORT_SMTP_PASSWORD
// and friends override values loaded from config.yaml so secrets can
// be supplied without baking them into the file on disk.
// TestNewConfigFromPath_EnvOverridesSMTP 验证 REPORT_SMTP_PASSWORD 等
// 环境变量覆盖 config.yaml 的值，使敏感字段可不写入磁盘文件。
func TestNewConfigFromPath_EnvOverridesSMTP(t *testing.T) {
	dir := t.TempDir()
	yaml := []byte(`
database:
  driver: mysql
  source: "user:pw@tcp(127.0.0.1:3306)/db"
  maxOpenConns: 5
  maxIdleConns: 2
  connMaxLifetime: "1m"
smtp:
  host: "smtp.yaml.example"
  port: "587"
  username: "yaml-user"
  password: "yaml-pass"
  insecureSkipVerify: false
  timeout: "10s"
reports:
  - name: "r1"
    workBook:
      prefix: "p_"
      dateFormat: "20060102"
      suffix: ".xlsx"
    sheets:
      - name: "S"
        sql: "SELECT 1"
        column: "c"
    message:
      from: "f@x"
      to: ["t@x"]
      subject: "subj"
`)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), yaml, 0o600); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	t.Setenv("REPORT_SMTP_HOST", "smtp.env.example")
	t.Setenv("REPORT_SMTP_PASSWORD", "env-pass")
	t.Setenv("REPORT_SMTP_INSECURESKIPVERIFY", "true")

	conf, err := NewConfigFromPath(dir)
	if err != nil {
		t.Fatalf("NewConfigFromPath: %v", err)
	}
	if conf.Smtp.Host != "smtp.env.example" {
		t.Errorf("smtp.host = %q, want env override", conf.Smtp.Host)
	}
	if conf.Smtp.Password != "env-pass" {
		t.Errorf("smtp.password = %q, want env override", conf.Smtp.Password)
	}
	if !conf.Smtp.InsecureSkipVerify {
		t.Error("smtp.insecureSkipVerify should be true from env")
	}
	// Untouched field still comes from yaml.
	if conf.Smtp.Username != "yaml-user" {
		t.Errorf("smtp.username = %q, want yaml value", conf.Smtp.Username)
	}
}

func validNestedConfig() *Config {
	return &Config{
		Database: &Database{Driver: "mysql", Source: "source"},
		Smtp: &Smtp{
			Host: "smtp.example.com", Port: "587", Username: "user", Password: "password",
		},
		Reports: []*Reports{
			{
				Name:     "report",
				WorkBook: &WorkBook{Prefix: "report_", DateFormat: "20060102", Suffix: ".xlsx"},
				Sheets:   []*Sheet{{Name: "Sheet1", Sql: "SELECT 1", Column: "Value"}},
				Message: &Message{
					From: "from@example.com", To: []string{"to@example.com"}, Subject: "subject",
				},
			},
		},
	}
}

func TestConfigValidateRequiredNestedFields(t *testing.T) {
	tests := []struct {
		name    string
		config  func() *Config
		wantErr bool
	}{
		{"nil config", func() *Config { return nil }, true},
		{"nil report", func() *Config {
			c := validNestedConfig()
			c.Reports[0] = nil
			return c
		}, true},
		{"missing workbook", func() *Config {
			c := validNestedConfig()
			c.Reports[0].WorkBook = nil
			return c
		}, true},
		{"missing sheet name", func() *Config {
			c := validNestedConfig()
			c.Reports[0].Sheets[0].Name = ""
			return c
		}, true},
		{"missing sheet sql", func() *Config {
			c := validNestedConfig()
			c.Reports[0].Sheets[0].Sql = ""
			return c
		}, true},
		{"missing sheet columns", func() *Config {
			c := validNestedConfig()
			c.Reports[0].Sheets[0].Column = ""
			return c
		}, true},
		{"optional attachment omitted", validNestedConfig, false},
		{"attachment enabled without content type", func() *Config {
			c := validNestedConfig()
			c.Reports[0].Message.Attachment = &Attachment{WithFile: true}
			return c
		}, true},
		{"attachment disabled without content type", func() *Config {
			c := validNestedConfig()
			c.Reports[0].Message.Attachment = &Attachment{WithFile: false}
			return c
		}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.config().Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestApplyConfigUpdate(t *testing.T) {
	current := validNestedConfig()
	callbackCount := 0
	current.SetOnChange(func(snapshot *Config) {
		callbackCount++
		if snapshot == current {
			t.Error("callback received live configuration instead of a snapshot")
		}
		// Mutating the callback snapshot must not alter the active config.
		snapshot.Database.Driver = "callback-mutation"
	})

	invalid := validNestedConfig()
	invalid.Reports[0].WorkBook = nil
	if err := applyConfigUpdate(current, invalid); err == nil {
		t.Fatal("applyConfigUpdate() accepted an invalid reload")
	}
	if current.Database.Driver != "mysql" || callbackCount != 0 {
		t.Fatalf("invalid reload changed active config or invoked callback: driver=%q callbacks=%d", current.Database.Driver, callbackCount)
	}

	next := validNestedConfig()
	next.Database.Driver = "postgresql"
	if err := applyConfigUpdate(current, next); err != nil {
		t.Fatalf("applyConfigUpdate() returned error: %v", err)
	}
	if current.Database.Driver != "postgresql" {
		t.Fatalf("active driver = %q, want postgresql", current.Database.Driver)
	}
	if callbackCount != 1 {
		t.Fatalf("callback count = %d, want 1", callbackCount)
	}
}

func TestReportPolicies(t *testing.T) {
	tests := []struct {
		name        string
		existing    ExistingFilePolicy
		partial     PartialFailurePolicy
		wantFile    ExistingFilePolicy
		wantPartial PartialFailurePolicy
		wantErr     bool
	}{
		{
			name:        "empty values keep backward-compatible defaults",
			wantFile:    ExistingFilePolicyOverwrite,
			wantPartial: PartialFailurePolicySend,
		},
		{
			name:        "explicit safe policies",
			existing:    ExistingFilePolicyError,
			partial:     PartialFailurePolicySkip,
			wantFile:    ExistingFilePolicyError,
			wantPartial: PartialFailurePolicySkip,
		},
		{
			name:        "timestamp and normalized casing",
			existing:    ExistingFilePolicy(" Timestamp "),
			partial:     PartialFailurePolicy(" SEND "),
			wantFile:    ExistingFilePolicyTimestamp,
			wantPartial: PartialFailurePolicySend,
		},
		{
			name:     "invalid existing file policy",
			existing: ExistingFilePolicy("replace"),
			wantErr:  true,
		},
		{
			name:    "invalid partial failure policy",
			partial: PartialFailurePolicy("ignore"),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := validNestedConfig()
			report := cfg.Reports[0]
			report.WorkBook.ExistingFilePolicy = tt.existing
			report.PartialFailurePolicy = tt.partial
			err := cfg.Validate()
			if (err != nil) != tt.wantErr {
				t.Fatalf("Validate() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if got := report.WorkBook.EffectiveExistingFilePolicy(); got != tt.wantFile {
				t.Errorf("EffectiveExistingFilePolicy() = %q, want %q", got, tt.wantFile)
			}
			if got := report.EffectivePartialFailurePolicy(); got != tt.wantPartial {
				t.Errorf("EffectivePartialFailurePolicy() = %q, want %q", got, tt.wantPartial)
			}
			clone := cfg.Clone()
			if clone.Reports[0].WorkBook.ExistingFilePolicy != tt.existing || clone.Reports[0].PartialFailurePolicy != tt.partial {
				t.Fatal("Clone() did not preserve report policies")
			}
		})
	}
}
