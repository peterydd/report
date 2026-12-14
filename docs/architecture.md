# 架构文档

> 适用版本：v1.1.x
> 配套阅读：[配置参考](configuration.md) · [开发指南](development.md) · [运维指南](operations.md)

## 1. 设计目标

| 目标 | 现状 | 备注 |
|------|------|------|
| 单进程内多报表顺序执行 | ✅ | 通过 `Reports` 切片 |
| 单报表内多 Sheet 并发查询 | ✅ | 受 `maxConcurrentSheets=8` 信号量约束 |
| 大结果集低内存 | ✅ | 临时文件暂存 + `excelize.StreamWriter`；需要足够临时磁盘 |
| 配置零停机生效 | ✅ | viper `WatchConfig` + `OnConfigChange` |
| 单二进制、可容器化 | ✅ | 33MB 静态二进制；多阶段 Dockerfile |
| 可测试 | ✅ | `db.MockDB` / `mail.MockMail` 覆盖所有边界 |

## 2. 分层

```
┌─────────────────────────────────────────────────────────────┐
│  CLI 层 (cmd/report)                                         │
│  - flag 解析（-version / -help）                              │
│  - ldflags 注入版本                                          │
│  - 调用 app.NewApp().Run()                                   │
└─────────────────────────┬───────────────────────────────────┘
                          │
┌─────────────────────────▼───────────────────────────────────┐
│  应用编排层 (internal/app)                                   │
│  - 加载/校验配置                                             │
│  - 建立 DB 连接并 defer Close                                │
│  - 遍历 Reports：                                            │
│      · 为每个 Sheet 启动 goroutine（受信号量限流）            │
│      · 收集结果到 channel                                    │
│      · 渲染 Excel → 发送邮件                                 │
└─────────────────────────┬───────────────────────────────────┘
                          │
┌─────────┬───────────────┼───────────────┬─────────────────┐
│         │               │               │                 │
▼         ▼               ▼               ▼                 ▼
┌──────┐ ┌─────────┐  ┌────────┐  ┌─────────┐      ┌──────────┐
│ db   │ │ excel   │  │ mail   │  │ config  │      │ (扩展点) │
│ pkg  │ │  pkg    │  │  pkg   │  │  pkg    │      │          │
└──────┘ └─────────┘  └────────┘  └─────────┘      └──────────┘
  4驱动   excelize     smtp        viper
  Mock    冻结+SUM     附件+TLS   热重载
```

### 2.1 依赖方向

```
cmd/report ──▶ internal/app ──▶ pkg/{db,excel,mail,config}
```

`internal/app` 不被 `pkg/*` 引用，避免循环依赖；`pkg/*` 之间也保持独立，仅通过标准库协作。

### 2.2 接口边界

| 接口 | 定义位置 | 实现 |
|------|----------|------|
| `db.DB`        | `pkg/db/db.go:49`         | MySQL/Oracle/PostgreSQL/ClickHouse + Mock |
| `mail.Mail`    | `pkg/mail/mail.go:37`     | SMTP 真实 + Mock |

`internal/app` 通过 `ReportDeps` 注入数据库、邮件工厂和工作簿工厂。生产环境由 `resolveDeps` 创建真实实现；测试可用 `NewAppWithDeps()` 注入 Mock（参见[开发指南](development.md#依赖注入)）。

## 3. 关键流程

### 3.1 启动时序

```
main() ──▶ app.NewApp()
                │
                ├─ config.NewConfig()
                │     ├─ viper.ReadInConfig()
                │     ├─ viper.Unmarshal(&Config)
                │     └─ Config.Validate()
                │
                └─ viper.WatchConfig() + OnConfigChange(...)
                              │
                              └─ 热重载时重新 Unmarshal + Validate
                                 并赋值回 cfg.Database / cfg.Smtp / cfg.Reports
                                 最后调用 cfg.NotifyChange()

main() ──▶ app.Run()
                │
                ├─ Clone 配置快照并解析 ReportDeps
                ├─ db.ConnectContext(ctx, source, poolConfig)
                ├─ for each report { for each sheet (concurrent) { ... } }
                └─ 返回 errors.Join 汇总的运行及清理错误
```

### 3.2 Sheet 并发模型

```go
results := make([]sheetResult, len(sheets))
sem := make(chan struct{}, min(len(sheets), maxConcurrentSheets))

for i, sheet := range sheets {
    wg.Add(1)
    select {
    case sem <- struct{}{}:                 // 获取令牌
    case <-ctx.Done():                      // 等待槽位时支持取消
        wg.Done()
        results[i].err = ctx.Err()
        continue
    }
    go func(i int, s *config.Sheet) {
        defer wg.Done()
        defer func() { <-sem }()            // 归还令牌
        // QueryStreamContext / QueryContext → 写入 results[i]
    }(i, sheet)
}

wg.Wait()
// 按配置顺序检查 results，收集工作表并汇总错误。
```

要点：
- **信号量**（channel buffer）控制并发上限为 8，避免耗尽 `maxOpenConns`
- **结果槽位按配置索引写入**，查询并发完成时仍保持工作表顺序
- 等待并发槽位、数据库查询与流式写入都支持 context 取消
- Sheet 失败会记录并允许其他 Sheet 继续；最终错误由 `RunContext` 汇总返回

### 3.3 流式查询 → 磁盘暂存 → Excel 流式写入

```go
err := db.QueryStream(sql, func(row []interface{}) error {
    return streamSheet.AppendRow(row) // 写入临时 gob 文件，不累积整张表
}, batchSize)
```

生成工作簿时，`excelize.StreamWriter` 从暂存文件逐行读取；内存随单行大小增长，临时磁盘用量随数据量增长。运行环境需要允许写入系统临时目录。

## 4. 数据结构

### 4.1 `config.Config`

```
Config
├── Database     *Database     // DSN + 连接池
├── Smtp         *Smtp         // host/port/user/pass/timeout
├── Reports      []*Reports
│     └── Reports
│         ├── Name    string
│         ├── WorkBook *WorkBook    // 文件名模板
│         ├── Sheets   []*Sheet
│         │     └── Sheet
│         │         ├── Name, Sql, Column
│         │         ├── IsSum, SumBeginColumn
│         │         └── EnableStream, BatchSize
│         └── Message  *Message
│               ├── From, To[], Cc[], Bcc[], Subject, Body, ContentType
│               └── Attachment *Attachment
├── mu           sync.RWMutex
└── onChange     func(*Config)
```

`Config.Validate()` 对所有必填字段做零值检查并返回首个错误。

### 4.2 `excel.Sheet`

| 字段 | 作用 |
|------|------|
| `data [][]interface{}` | 普通模式的完整结果 |
| `spoolPath string` | 流式模式的临时行数据文件 |
| `enableStream bool` | 标记 |
| `rowCount int` | 流式下只增不重复计算 |

### 4.3 `mail.Message`

| 字段 | 关键点 |
|------|--------|
| `from / to / cc / bcc` | 都为字符串切片；`bcc` 不会出现在 `Header` 中（隐私）但会出现在 `Rcpt` 中 |
| `contentType` | 如 `text/plain;charset=utf-8` / `text/html;charset=utf-8` |
| `attachment *Attach` | `withFile=true` 时 `mail.Send` 会读取 `name` 指定的文件并 base64 编码 |

## 5. 错误处理策略

| 层 | 策略 |
|----|------|
| `cmd/report/main.go` | `RunContext` 返回错误时用 `log.Fatalf`，让 CLI 以非零状态退出 |
| `internal/app.RunContext` | 单 Sheet / 单报表失败会记录并继续处理后续报表，最后用 `errors.Join` 返回汇总错误 |
| 清理 | 数据库关闭错误会合并进返回值；流式工作表暂存文件在退出时清理 |
| `pkg/*` | 通过 `fmt.Errorf("...: %w", err)` 包装，调用方判断 `errors.Is/As` |
| `pkg/db` | 错误时关闭 rows，避免连接泄漏 |
| `pkg/mail` | 任意一步失败都会 `c.Close()`，SMTP 连接不留尾巴 |

## 6. 可观测性

当前实现使用 `log.Printf` 输出关键事件：

| 事件 | 格式 |
|------|------|
| 配置加载 | `configuration loaded successfully` |
| Sheet 流式 | `sheet %s using streaming mode, batch size: %d` |
| Sheet 查询完成 | `sheet %s query completed, %d rows fetched` |
| 报表生成 | `report %s generated successfully` |
| 邮件发送 | `email %s sent successfully` |
| 失败 | `... failed: %v` |

生产建议：替换为结构化日志库（zap/zerolog）并接入集中日志系统。详细操作见 [运维指南](operations.md#日志采集)。

## 7. 扩展点

### 7.1 添加新的数据库驱动

1. 在 `pkg/db/db.go` 中追加 `DBType` 常量
2. 实现 `Connect / Query / QueryStream / Execute / Close`
3. 在 `NewDBFactory` 中注册
4. 写一组 Mock + 集成测试

### 7.2 添加新的导出格式（PDF / CSV）

1. 创建 `pkg/pdf` 或 `pkg/csv`，实现类似 `NewSpreadSheet(...).Create()` 的接口
2. 在 `internal/app` 中根据配置选择导出器
3. 文档：[开发指南 → 添加新导出格式](development.md#添加新的导出格式)

### 7.3 依赖注入

依赖注入已通过 `ReportDeps` 实现，应用可以直接替换数据库、邮件和工作簿工厂：

```go
app := NewAppWithDeps(conf, &ReportDeps{
    DB:          mockDB,
    MailFactory: mockMailFactory,
    NewWorkbook: mockWorkbookFactory,
})
```

这样测试无需连接真实数据库或 SMTP。详见[开发指南](development.md#依赖注入)。

## 8. 已知限制

| 限制 | 影响 | 计划 |
|------|------|------|
| 邮件发送阻塞主流程 | 大量小报表串行 | v1.2 worker pool |
| SMTP 发送失败不重试 | 网络抖动时当前报表发送失败 | v1.2 重试策略 |
| 仅支持 SMTP 协议 | OAuth2 等认证方式不可用 | 长期评估 |
| 无审计/监控指标 | 难以追责 | v1.2 |

数据库连接与查询已支持可配置的瞬时错误重试；详见[配置参考](configuration.md)。

## 9. 决策记录（ADR）

- **为什么用 `database/sql` 而不是 ORM？** 报表场景下 ORM 抽象成本不划算，且 `database/sql` 自带连接池。
- **为什么用 `excelize/v2`？** Go 生态最成熟的 xlsx 库，支持公式/冻结/流式写。
- **为什么不用 `gomail.v2`？** 它更现代，但本项目起步早（v0.1），手写 MIME 也能完全控制；后续 v1.2 会评估迁移。
- **为什么 internal 包叫 `app` 而不是 `report`？** 避免与项目名 `report` 重复（见 [migration.md](migration.md)）。
