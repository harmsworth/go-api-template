# 03 · 配置与平台能力 —— Refresh TTL 与开发邮件

## 1. 这一阶段做什么

这一篇补两个“平台能力”：

1. 给 JWT 配置增加 `refresh_ttl_hours`，把 Access Token 缩短、Refresh Token 放长；
2. 新建 `internal/platform/mail/`，提供开发环境可用的邮件实现。

不写业务逻辑，只准备 Service 后面要用的外部能力。

---

## 2. 为什么要做

### 2.1 为什么 Access Token 要变短

V1.0 只有一个 24 小时的 Access Token。引入 Refresh Token 后：

```text
Access Token   短期（1 小时）→ 泄露窗口小
Refresh Token  长期（7 天）→ 用户不用频繁登录
```

如果 Access Token 仍然 24 小时，Refresh Token 就几乎没有存在价值。

### 2.2 为什么需要 MailSender

密码重置需要发邮件。但 Service 不应该直接依赖 SMTP：

- 单元测试会连真实邮件服务器；
- 开发环境没有邮件配置就跑不起来；
- 换邮件服务商要改业务代码。

所以先抽象成一个最小接口（接口在 Service 层定义，第 07 篇会写）：

```go
type MailSender interface {
	SendPasswordReset(ctx context.Context, to, token string) error
}
```

平台层只提供开发环境实现 `LogSender`：把 token 打到日志里。

### 2.3 依赖谁 / 谁依赖它

```text
config.go / config.yaml
    ↓ main.go 读取，传给 jwt.New 和 NewService

mail.go
    ↓ main.go 构造 LogSender，注入 Service
```

---

## 3. 手动执行什么命令

本篇不需要新依赖：

```powershell
go build ./...
```

---

## 4. 创建/修改什么文件

```text
修改：internal/platform/config/config.go
修改：configs/config.yaml
新增：internal/platform/mail/mail.go
```

---

## 5. 把什么代码写进去

### 5.1 修改 `internal/platform/config/config.go`

把 `JWTConfig` 改成：

```go
type JWTConfig struct {
	Secret string `yaml:"secret"`
	// TTLHours 是 Access Token 的有效期。引入 refresh token 后应保持较短。
	TTLHours int `yaml:"ttl_hours"`
	// RefreshTTLHours 是 Refresh Token 的有效期，通常远长于 Access Token。
	RefreshTTLHours int    `yaml:"refresh_ttl_hours"`
	Issuer          string `yaml:"issuer"`
}
```

默认值改成：

```go
	if cfg.JWT.TTLHours <= 0 {
		cfg.JWT.TTLHours = 1
	}
	if cfg.JWT.RefreshTTLHours <= 0 {
		cfg.JWT.RefreshTTLHours = 24 * 7
	}
	if cfg.JWT.Issuer == "" {
		cfg.JWT.Issuer = "go-api-template"
	}
```

### 5.2 修改 `configs/config.yaml`

```yaml
jwt:
  secret: "dev-only-secret-change-me"
  # Access Token 有效期：引入 refresh token 后保持较短。
  ttl_hours: 1
  # Refresh Token 有效期：7 天。
  refresh_ttl_hours: 168
  issuer: "go-api-template"
```

### 5.3 新增 `internal/platform/mail/mail.go`

```go
// Package mail 提供最小的邮件发送能力。
// 当前只有开发环境的 LogSender：它把邮件内容写进日志，不真正发送。
// 生产环境接入 SMTP / 第三方邮件服务时，新增一个实现即可，业务层不用改。
package mail

import (
	"context"
	"log/slog"
)

// LogSender 是开发环境实现：把邮件内容打印到日志。
// 注意：日志里会出现重置 token，只适合本地开发，生产必须替换成真实实现。
type LogSender struct{}

func NewLogSender() *LogSender { return &LogSender{} }

// SendPasswordReset 发送密码重置邮件。
// 这里只记录收件人和 token，方便本地复制 token 走完重置流程。
func (s *LogSender) SendPasswordReset(_ context.Context, to, token string) error {
	slog.Info("password reset mail (dev)", "to", to, "token", token)
	return nil
}
```

---

## 6. 解释关键代码

### 6.1 两个 TTL 的换算位置

`config.go` 只保存小时数，`main.go` 负责换算：

```go
jwt.New(cfg.JWT.Secret, time.Duration(cfg.JWT.TTLHours)*time.Hour, cfg.JWT.Issuer)
```

Service 的 Refresh TTL 也在 `main.go` 换算：

```go
time.Duration(cfg.JWT.RefreshTTLHours) * time.Hour
```

这样配置层不依赖 `time.Duration`，保持简单。

### 6.2 为什么 `LogSender` 要打印 token

本地开发没有真实邮箱，但又要走完密码重置流程：

```text
请求重置 → 日志里出现 token → 复制 token → 调用 reset-password
```

生产必须换成 SMTP 实现，**不能把 token 打进日志**。

### 6.3 为什么接口不放在 platform

`MailSender` 是 Service 的依赖，按“消费者定义接口”的约定，它定义在 `service.go`（第 07 篇）。
`platform/mail` 只提供实现，不知道 Service 的存在。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
```

期望：

- `gofmt -l .` 为空；
- `go build ./...` 通过；
- `configs/config.yaml` 里有 `refresh_ttl_hours: 168`。

可以临时启动一次服务，确认配置能被读取：

```powershell
make run
```

服务能启动即可，Ctrl+C 退出。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 只改 `config.yaml`，不改 `config.go` | 新字段不会被解析 |
| `TTLHours` 仍是 24 | Access Token 仍然太长，Refresh Token 意义不大 |
| 把 `LogSender` 当成生产实现 | 重置 token 会进入生产日志 |
| 在 `config.go` 里直接换算 `time.Duration` | 配置层被迫依赖时间单位细节 |

---

## 9. 下一篇

配置和邮件已经就绪。下一篇 [04 HTTP 契约](./04-proto-contract.md)
会把 Level 2 的 API 变化一次性写进 proto，并生成 Go 代码。
