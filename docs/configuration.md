# 配置参考

> 适用版本：v1.1.x
> 配置文件：`config.yaml`（也可放在 `./configs/config.yaml` 等，详见 [配置搜索路径](#配置搜索路径)）

## 1. 配置搜索路径

启动时按顺序查找 `config.yaml`：

```
/             (容器挂载点)
./
./configs
../configs
../../configs
```

找到第一个即用，未找到则报错退出。

设置 `CONFIG_PATH` 后，只从该目录读取 `config.yaml`；配置文件变化仍会触发热重载。正在运行的 `Run()` 使用启动时的配置快照，新配置供之后的 `Run()` 调用使用。

## 2. 顶层结构

```yaml
database: { ... }     # 必填
smtp:     { ... }     # 必填
reports:  [ ... ]     # 必填，至少 1 个
```

## 3. `database` 块

| 字段 | 类型 | 必填 | 默认 | 说明 |
|------|------|------|------|------|
| `driver` | string | ✅ | - | `mysql` / `postgresql` / `oracle` / `clickhouse` |
| `source` | string | ✅ | - | DSN 连接串（见各驱动示例） |
| `maxOpenConns` | int | ❌ | 25 | 连接池最大打开数 |
| `maxIdleConns` | int | ❌ | 5  | 连接池最大空闲数 |
| `connMaxLifetime` | string (duration) | ❌ | `3m` | 连接最长存活时间 |
| `retryMaxAttempts` | int | ❌ | `1` | 暂时性连接/查询错误的总尝试次数，含首次，范围 `0`–`10`；省略、设为 `0` 或 `1` 时不重试 |
| `retryInitialDelay` | string (duration) | ❌ | `250ms` | 首次重试等待时间，后续指数退避；每次等待随机取退避值的 50%–100% |
| `retryMaxDelay` | string (duration) | ❌ | `2s` | 重试等待上限，须不小于初始等待时间 |

只对可识别的网络、连接、死锁和锁等待超时错误重试。Context 取消会立即停止等待。流式查询在已经向工作表写入任意数据后不会重试，以免重复行。

### 3.1 各驱动 DSN 示例

#### MySQL

```
user:pass@tcp(127.0.0.1:3306)/dbname?charset=utf8mb4&parseTime=true&loc=Local
```

常用参数：
- `charset=utf8mb4` — 推荐，支持 emoji
- `parseTime=true` — 自动解析 DATETIME 到 `time.Time`
- `loc=Local` — 使用本地时区

#### PostgreSQL

```
postgres://user:pass@127.0.0.1:5432/dbname?sslmode=disable
```

参数：
- `sslmode=disable` — 仅测试；生产建议 `require` 或 `verify-full`
- `connect_timeout=10`

#### Oracle

```
oracle://user:pass@127.0.0.1:1521/FREEPDB1
```

#### ClickHouse

```
clickhouse://user:pass@127.0.0.1:9000/dbname?dial_timeout=10s
```

参数：
- `dial_timeout=10s`
- `read_timeout=30s`

### 3.2 调优建议

| 场景 | maxOpenConns | maxIdleConns | connMaxLifetime |
|------|--------------|--------------|------------------|
| 单报表少 sheet | 10 | 2 | 3m |
| 单报表多 sheet 并发 | ≥ sheet 数（受信号量 8 约束） | 5–10 | 3m |
| 高频调度 | 50 | 10 | 5m |
| 跨地域长延迟 | 30 | 5 | 1m（主动重建） |

## 4. `smtp` 块

| 字段 | 类型 | 必填 | 默认 | 说明 |
|------|------|------|------|------|
| `host` | string | ✅ | - | SMTP 服务器域名 |
| `port` | string | ✅ | - | 通常 `25` / `465` / `587` |
| `username` | string | ✅ | - | 认证账号 |
| `password` | string | ✅ | - | 认证密码（推荐用环境变量） |
| `insecureSkipVerify` | bool | ❌ | `false` | 跳过 TLS 证书校验（**生产环境必须 false**） |
| `timeout` | string (duration) | ❌ | `30s` | 连接与写超时 |

示例：

```yaml
smtp:
  host: smtp.gmail.com
  port: "587"
  username: ${SMTP_USER}        # viper 支持环境变量插值
  password: ${SMTP_PASSWORD}
  insecureSkipVerify: false
  timeout: 30s
```

## 5. `reports` 列表

每个报表对象：

```yaml
- name: string              # 必填
  partialFailurePolicy: send # send | skip；默认 send
  workBook:                 # 必填
    prefix: string
    dateFormat: string      # Go 时间格式或日期占位符
    suffix: string          # 通常 .xlsx
    existingFilePolicy: overwrite # overwrite | error | timestamp
  sheets:                   # 必填，至少 1 个
    - { ... }
  message:                  # 必填
    { ... }
```

### 5.1 `workBook`

| 字段 | 必填 | 说明 |
|------|------|------|
| `prefix` | ❌ | 文件名前缀（可用业务名） |
| `dateFormat` | ❌ | 日期格式，默认空；兼容 Go 布局（如 `20060102`），也支持 `{{last_month:YYYY-MM}}` |
| `suffix` | ❌ | 文件后缀，默认空 |
| `existingFilePolicy` | ❌ | 同名文件策略：`overwrite`（默认，兼容旧行为）、`error` 或 `timestamp` |

> 注意：**最终文件名 = `prefix + 格式化日期 + suffix`**，三者拼装，不带路径。每次运行使用同一个时间值渲染文件名和邮件正文。
> 兼容 Go 时间布局（如 `20060102_150405`）；自定义格式支持 `YYYY`、`YY`、`MM`、`DD`、`HH`、`mm`、`ss`。使用 `{{last_month:格式}}` 表示上个月，例如 `{{last_month:YYYY-MM}}`。上个月按日历月计算，月末运行也不会越月。

`existingFilePolicy` 行为：

- `overwrite`：原子发布新工作簿并替换同名文件（默认，兼容旧版本）
- `error`：目标已存在时返回错误，不覆盖旧文件
- `timestamp`：目标已存在时在扩展名前追加高精度时间戳

报表级 `partialFailurePolicy` 控制部分 Sheet 查询失败时的行为：`send` 会继续发送由健康 Sheet 组成的部分报表（默认，兼容旧版本）；`skip` 会跳过生成和发送，但仍返回聚合错误。

### 5.2 `sheets[]`

| 字段 | 类型 | 必填 | 默认 | 说明 |
|------|------|------|------|------|
| `name` | string | ✅ | - | Sheet 名（同时是工作表标签） |
| `sql` | string | ✅ | - | 待执行的 SELECT 语句 |
| `column` | string | ✅ | - | 逗号分隔的表头，如 `"日期,产品,金额"` |
| `isSum` | bool | ❌ | `false` | 是否在末行追加合计 |
| `sumBeginColumn` | int | `isSum=true` 时必填 | - | 从哪一列开始求和（1-based，最小为 2；A 列保留总计标签） |
| `enableStream` | bool | ❌ | `false` | 是否流式查询（>10 万行建议 `true`） |
| `batchSize` | int | ❌ | `10000` | 流式暂存文件每写入多少行 flush 一次 |

`isSum=true` 时，会在最后一行 A 列写入 "Total/总计"，并对 `sumBeginColumn` 起的所有列写 `=SUM(列:列)` 公式。

### 5.3 `message`

| 字段 | 类型 | 必填 | 默认 | 说明 |
|------|------|------|------|------|
| `from` | string | ✅ | - | 发件人邮箱 |
| `to` | []string | ✅ | - | 主要收件人，至少 1 个 |
| `cc` | []string | ❌ | `[]` | 抄送 |
| `bcc` | []string | ❌ | `[]` | 密送（不出现在邮件头中） |
| `subject` | string | ✅ | - | 主题 |
| `body` | string | ❌ | `""` | 正文 |
| `contentType` | string | ❌ | `text/plain;charset=utf-8` | MIME 类型 |
| `attachment.contentType` | string | ❌ | - | 附件 MIME，推荐 `application/vnd.openxmlformats-officedocument.spreadsheetml.sheet` |
| `attachment.withFile` | bool | ❌ | `false` | 是否带附件 |

> **历史 bug**：`buildRecipients` 早期版本误把 `bcc` 替换为 `cc`，已在 v1.0.1 修复（见 [CHANGELOG](../CHANGELOG.md)）。

## 6. 完整配置示例

```yaml
database:
  driver: "mysql"
  source: "report:secret@tcp(10.0.0.10:3306)/reporting?charset=utf8mb4&parseTime=true&loc=Local"
  maxOpenConns: 30
  maxIdleConns: 8
  connMaxLifetime: "5m"

smtp:
  host: "smtp.exmail.qq.com"
  port: "465"
  username: "report@example.com"
  password: "your-password"
  insecureSkipVerify: false
  timeout: "30s"

reports:
  - name: "daily_sales"
    partialFailurePolicy: "skip"
    workBook:
      prefix: "销售报表_"
      dateFormat: "{{last_month:YYYY-MM}}"
      suffix: ".xlsx"
      existingFilePolicy: "error"
    sheets:
      - name: "订单明细"
        sql: |
          SELECT order_id, customer, amount, created_at
          FROM orders
          WHERE created_at >= CURDATE()
        column: "订单号,客户,金额,创建时间"
        isSum: true
        sumBeginColumn: 3
        enableStream: false
        batchSize: 10000
      - name: "客户汇总"
        sql: |
          SELECT customer, COUNT(*) AS cnt, SUM(amount) AS total
          FROM orders
          WHERE created_at >= CURDATE()
          GROUP BY customer
        column: "客户,订单数,总金额"
        isSum: true
        sumBeginColumn: 2
        enableStream: true
        batchSize: 20000
    message:
      from: "report@example.com"
      to: ["manager@example.com"]
      cc: ["team-lead@example.com"]
      bcc: ["audit@example.com"]
      subject: "销售报表 - {{last_month:YYYY-MM}}"
      body: |
        您好，
        附件是 {{last_month:YYYY-MM}} 的销售数据，请查收。
      contentType: "text/plain;charset=utf-8"
      attachment:
        contentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
        withFile: true
```

## 7. 配置热重载

工具使用 [viper](https://github.com/spf13/viper) 的 `WatchConfig`：

- 修改 `config.yaml` 后保存即生效
- 新值在**下一个 sheet / 报表**开始时读取
- 正在执行的报表不会被中断
- 校验失败时**不**覆盖当前配置，原配置继续生效

> v1.1 计划：通过 `SetOnChange` 回调主动通知告警通道。

## 8. 校验

`Config.Validate()` 会按以下顺序检查（首个错误即返回）：

1. `database` 块存在
2. `database.driver` 非空
3. `database.source` 非空
4. `smtp` 块存在
5. `smtp.host/port/username/password` 全部非空
6. `reports` 至少 1 个
7. 每个 `report.name` 非空
8. 每个 `report.sheets` 至少 1 个
9. 每个 `report.message.from/to/subject` 必填

## 9. 常见问题

### Q: `{{date}}` 占位符为什么不生效？
A: 当前未做模板渲染，主题里出现 `{{...}}` 会原样发送。v1.1 计划支持。

### Q: 数据库密码能写环境变量吗？
A: 支持 viper 插值：`password: ${SMTP_PASSWORD}`，需设置对应环境变量。

### Q: 多报表共享同一份 DB 配置？
A: 当前是 `database` 顶层唯一，所有报表共用。v1.1 计划支持按报表覆盖 DSN。
