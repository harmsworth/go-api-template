# 05 · 服务层装配 —— 先把依赖接好

## 1. 这一阶段做什么

这一篇不改业务方法，只做“接线”：

- 把 Service 的依赖从 2 个扩到 6 个；
- 定义 `MailSender` 接口；
- 修改 `NewService` 构造签名；
- 在 `cmd/server/main.go` 里同步构造新的 Repository 和 MailSender。

完成后，项目仍然编译通过，但 Service 的业务方法还是 V1.0 行为。

---

## 2. 为什么要做

### 2.1 为什么先接线

后面要加的能力都需要新依赖：

| 能力 | 新依赖 |
| ---- | ------ |
| Refresh Token | `RefreshTokenRepository` |
| Password Reset | `PasswordResetRepository` + `MailSender` |
| Refresh TTL | `refreshTTL time.Duration` |

如果每加一个功能就改一次 `NewService` 和 `main.go`，会反复动同一个构造函数。
先把依赖一次性接好，后面只往 Service 里加方法，不再改构造签名。

### 2.2 为什么 main.go 必须同步改

本项目不使用 Wire，依赖全部在 `main.go` 手动构造：

```go
repo := user.NewRepository(db)
refreshTokens := user.NewRefreshTokenRepository(db)
resetTokens := user.NewPasswordResetRepository(db)
service := user.NewService(repo, refreshTokens, resetTokens, jwtManager, mail.NewLogSender(), refreshTTL)
```

`NewService` 参数一变，`main.go` 必须跟着改，否则 main 包编译失败。

### 2.3 依赖谁 / 谁依赖它

```text
Repository / RefreshTokenRepository / PasswordResetRepository（第 02 篇）
TokenIssuer（V1.0 已有 jwt.Manager）
MailSender（本篇定义）
        ↓
NewService
        ↓
main.go
```

---

## 3. 手动执行什么命令

```powershell
go build ./...
```

---

## 4. 创建/修改什么文件

```text
修改：internal/user/service.go
修改：cmd/server/main.go
```

---

## 5. 把什么代码写进去

### 5.1 修改 `internal/user/service.go`：新增 MailSender

在 `TokenIssuer` 接口下面加：

```go
// MailSender 是 Service 对“发送密码重置邮件”能力的最小依赖。
// 开发环境用 platform/mail.LogSender 实现，生产可替换成 SMTP 实现。
type MailSender interface {
	SendPasswordReset(ctx context.Context, to, token string) error
}
```

### 5.2 修改 `service` 结构

把原来的：

```go
type service struct {
	repo   Repository
	tokens TokenIssuer
}
```

改成：

```go
type service struct {
	repo          Repository
	refreshTokens RefreshTokenRepository
	resetTokens   PasswordResetRepository
	tokens        TokenIssuer
	mail          MailSender
	refreshTTL    time.Duration
}
```

> `refreshTokens` / `resetTokens` / `mail` 现在还没被方法使用，Go 允许结构体字段暂时未使用。

### 5.3 修改 `NewService`

```go
func NewService(
	repo Repository,
	refreshTokens RefreshTokenRepository,
	resetTokens PasswordResetRepository,
	tokens TokenIssuer,
	mail MailSender,
	refreshTTL time.Duration,
) Service {
	if refreshTTL <= 0 {
		refreshTTL = 24 * 7 * time.Hour
	}
	return &service{
		repo:          repo,
		refreshTokens: refreshTokens,
		resetTokens:   resetTokens,
		tokens:        tokens,
		mail:          mail,
		refreshTTL:    refreshTTL,
	}
}
```

### 5.4 修改 `cmd/server/main.go`

imports 增加：

```go
	"go-api-template/internal/platform/mail"
```

组装部分改成：

```go
	// 3. 创建 JWT Manager。
	jwtManager := jwt.New(cfg.JWT.Secret, time.Duration(cfg.JWT.TTLHours)*time.Hour, cfg.JWT.Issuer)

	// 4. 组装 User Feature：repo → service → handler。
	// 邮件发送在开发环境用日志实现；生产替换成 SMTP 实现即可，Service 不用改。
	repo := user.NewRepository(db)
	refreshTokens := user.NewRefreshTokenRepository(db)
	resetTokens := user.NewPasswordResetRepository(db)
	service := user.NewService(
		repo,
		refreshTokens,
		resetTokens,
		jwtManager,
		mail.NewLogSender(),
		time.Duration(cfg.JWT.RefreshTTLHours)*time.Hour,
	)
	handler, err := user.NewHandler(service)
```

---

## 6. 解释关键代码

### 6.1 为什么 `NewService` 参数这么多

Service 的依赖是它真正需要的能力：

- `repo`：用户数据；
- `refreshTokens`：refresh token 存储；
- `resetTokens`：重置令牌存储；
- `tokens`：签发 access token；
- `mail`：发送重置邮件；
- `refreshTTL`：refresh token 有效期。

每个都通过接口传入，Service 不 import 具体实现。

### 6.2 为什么 `refreshTTL` 要兜底

```go
if refreshTTL <= 0 {
    refreshTTL = 24 * 7 * time.Hour
}
```

防止配置缺失时 Refresh Token 一签发就过期。默认 7 天，和 `config.yaml` 一致。

### 6.3 为什么现在不改业务方法

这一篇是“接线”，不是“功能”：

```text
依赖接好 → go build 通过 → 后面每篇只加方法
```

这样每篇的改动范围更小，出错时更容易定位。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
```

期望：

- `gofmt -l .` 为空；
- `go build ./...` 通过；
- `main.go` 里能看到 `NewRefreshTokenRepository`、`NewPasswordResetRepository`、`mail.NewLogSender()`。

如果报 `not enough arguments in call to NewService`，说明 main 没同步；
如果报 `undefined: mail`，说明 import 没加。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 只改 `NewService`，不改 `main.go` | main 包编译失败 |
| 把 `MailSender` 定义在 platform/mail | Service 依赖实现层，违反消费者定义 |
| 忘记 `refreshTTL` 兜底 | 配置缺失时 token 立即过期 |
| 把具体 `*mail.LogSender` 类型写进 Service 字段 | 测试无法替换 fake |

---

## 9. 下一篇

依赖已经接好。下一篇 [06 服务层：凭据](./06-service-credentials.md)
会写双 token 的签发、刷新和改密吊销。
