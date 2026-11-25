# 02 · 领域错误与存储层 —— 把表封装成 Repository

## 1. 这一阶段做什么

这一篇把上一篇定义的三张表变成可调用的存储能力：

- 在 `errors.go` 里定义 Level 2 需要的领域错误；
- 在 `service.go` 里补 `RefreshTokenRepository`、`PasswordResetRepository` 接口；
- 在 `refresh_token.go` / `password_reset.go` 里写 GORM 实现。

注意：本篇**不改** `Repository.List`，分页查询的存储改造留到第 08 篇。

---

## 2. 为什么要做

### 2.1 Repository 的职责

Repository 只做三件事：

1. 执行 SQL；
2. 把数据库错误翻译成领域错误；
3. 返回 Go 结构体。

它不判断业务规则，也不知道 HTTP。

### 2.2 接口为什么写在 `service.go`

本项目约定：**接口由消费者定义**。

- `RefreshTokenRepository` 的消费者是 Service；
- `PasswordResetRepository` 的消费者也是 Service。

所以接口定义在 `service.go`，实现放在 `refresh_token.go` / `password_reset.go`。
这不是文件放错，而是“消费者定义接口，提供者实现接口”。

### 2.3 依赖谁 / 谁依赖它

```text
service.go（接口）
    ↑
refresh_token.go / password_reset.go（实现）
    ↓
gorm.DB
```

`cmd/server/main.go` 后面会调用 `NewRefreshTokenRepository` / `NewPasswordResetRepository` 来构造它们。

---

## 3. 手动执行什么命令

本篇不需要新依赖，直接编译：

```powershell
go build ./...
```

需要数据库时执行迁移（上一篇已完成）：

```powershell
make migrate-up
```

---

## 4. 创建/修改什么文件

```text
修改：internal/user/errors.go
修改：internal/user/service.go（只补接口）
修改：internal/user/refresh_token.go（补 Repository）
修改：internal/user/password_reset.go（补 Repository）
```

---

## 5. 把什么代码写进去

### 5.1 修改 `internal/user/errors.go`

在 `var (...)` 里追加：

```go
	// ErrInvalidSort 列表排序条件不合法。
	ErrInvalidSort = errors.New("user: invalid sort")

	// ErrPermissionDenied 当前用户无权操作目标资源。
	ErrPermissionDenied = errors.New("user: permission denied")

	// ErrInvalidRefreshToken refresh token 无效、已过期或已被轮换。
	ErrInvalidRefreshToken = errors.New("user: invalid refresh token")

	// ErrRefreshTokenNotFound 是 Repository 内部错误，由 Service 翻译成 ErrInvalidRefreshToken。
	ErrRefreshTokenNotFound = errors.New("user: refresh token not found")

	// ErrInvalidResetToken 密码重置令牌无效、已过期或已被使用。
	ErrInvalidResetToken = errors.New("user: invalid reset token")

	// ErrResetTokenNotFound 是 Repository 内部错误，由 Service 翻译成 ErrInvalidResetToken。
	ErrResetTokenNotFound = errors.New("user: reset token not found")
```

> `ErrInvalidPageToken` 在 V1.0 已经存在，不要重复声明。
> `ErrInvalidFilter` 已随过滤参数拆字段而删除；`ErrInvalidSort` 在第 08 篇使用；
> `ErrPermissionDenied` 在第 06/09 篇使用。先统一放这里，避免后面反复改错误文件。

### 5.2 修改 `internal/user/service.go`：只补两个接口

在 `Repository` 接口下面追加：

```go
// RefreshTokenRepository 是 refresh token 的存储接口。
type RefreshTokenRepository interface {
	Create(ctx context.Context, token *RefreshToken) error
	FindByHash(ctx context.Context, tokenHash string) (*RefreshToken, error)
	Rotate(ctx context.Context, oldHash string, next *RefreshToken) error
	// RevokeByHash 吊销指定的 refresh token；不存在或已吊销时返回 nil（幂等）。
	RevokeByHash(ctx context.Context, tokenHash string) error
	// RevokeAllForUser 吊销某个用户所有仍然有效的 refresh token。
	RevokeAllForUser(ctx context.Context, userID int64) error
}

// PasswordResetRepository 是密码重置令牌的存储接口。
type PasswordResetRepository interface {
	Create(ctx context.Context, token *PasswordResetToken) error
	// Consume 原子地消费令牌并返回它所属的 userID。
	Consume(ctx context.Context, tokenHash string) (int64, error)
}
```

**本篇不要动 `Repository.List`**，它还是 V1.0 的 `List(ctx, offset, limit)`。

### 5.3 把 `internal/user/refresh_token.go` 补完整

```go
package user

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

// RefreshToken 是 refresh token 的持久化结构。
// 数据库只保存 token 的 SHA-256 哈希，原始 token 只出现在响应里。
type RefreshToken struct {
	ID        int64  `gorm:"primaryKey;autoIncrement"`
	UserID    int64  `gorm:"not null;index:idx_refresh_tokens_user_id"`
	TokenHash string `gorm:"size:64;not null;uniqueIndex:idx_refresh_tokens_token_hash"`
	ExpiresAt time.Time
	CreatedAt time.Time
	RevokedAt *time.Time
}

// TableName 显式指定表名，与 migrations/000002_add_refresh_tokens.up.sql 保持一致。
func (RefreshToken) TableName() string { return "refresh_tokens" }

// refreshTokenRepository 是基于 GORM 的实现。
type refreshTokenRepository struct {
	db *gorm.DB
}

// NewRefreshTokenRepository 创建 refresh token 的 Repository 实现。
func NewRefreshTokenRepository(db *gorm.DB) RefreshTokenRepository {
	return &refreshTokenRepository{db: db}
}

func (r *refreshTokenRepository) Create(ctx context.Context, token *RefreshToken) error {
	return r.db.WithContext(ctx).Create(token).Error
}

func (r *refreshTokenRepository) FindByHash(ctx context.Context, tokenHash string) (*RefreshToken, error) {
	var token RefreshToken
	if err := r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&token).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRefreshTokenNotFound
		}
		return nil, err
	}
	return &token, nil
}

// RevokeByHash 吊销指定的 refresh token。
// 不存在或已经吊销时也返回 nil，保证退出登录是幂等操作。
func (r *refreshTokenRepository) RevokeByHash(ctx context.Context, tokenHash string) error {
	now := time.Now()
	return r.db.WithContext(ctx).
		Model(&RefreshToken{}).
		Where("token_hash = ? AND revoked_at IS NULL", tokenHash).
		Update("revoked_at", now).Error
}

// RevokeAllForUser 吊销某个用户所有仍然有效的 refresh token。
func (r *refreshTokenRepository) RevokeAllForUser(ctx context.Context, userID int64) error {
	now := time.Now()
	return r.db.WithContext(ctx).
		Model(&RefreshToken{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", now).Error
}

// Rotate 在一个事务里完成“吊销旧 token + 写入新 token”。
// 只有旧 token 仍然有效（未吊销、未过期）时才会成功；
// 并发使用同一个 refresh token 时，只有一个事务能成功。
func (r *refreshTokenRepository) Rotate(ctx context.Context, oldHash string, next *RefreshToken) error {
	now := time.Now()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&RefreshToken{}).
			Where("token_hash = ? AND revoked_at IS NULL AND expires_at > ?", oldHash, now).
			Update("revoked_at", now)
		if result.Error != nil {
			// 数据库执行失败（连接、死锁、SQL 错误等），原样返回交给上层按 500 处理。
			return result.Error
		}
		if result.RowsAffected == 0 {
			// SQL 成功但没命中任何行：token 不存在、已吊销、已过期，
			// 或被并发请求抢先轮换，统一按无效 token 处理。
			return ErrRefreshTokenNotFound
		}
		return tx.Create(next).Error
	})
}
```

### 5.4 把 `internal/user/password_reset.go` 补完整

```go
package user

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// PasswordResetToken 是密码重置令牌的持久化结构。
// 数据库只保存 SHA-256 哈希；UsedAt 非空表示该令牌已经被消费。
type PasswordResetToken struct {
	ID        int64  `gorm:"primaryKey;autoIncrement"`
	UserID    int64  `gorm:"not null;index:idx_password_reset_tokens_user_id"`
	TokenHash string `gorm:"size:64;not null;uniqueIndex:idx_password_reset_tokens_token_hash"`
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

// TableName 显式指定表名，与 migrations/000003_add_password_reset_tokens.up.sql 保持一致。
func (PasswordResetToken) TableName() string { return "password_reset_tokens" }

// passwordResetRepository 是基于 GORM 的实现。
type passwordResetRepository struct {
	db *gorm.DB
}

// NewPasswordResetRepository 创建密码重置令牌的 Repository 实现。
func NewPasswordResetRepository(db *gorm.DB) PasswordResetRepository {
	return &passwordResetRepository{db: db}
}

func (r *passwordResetRepository) Create(ctx context.Context, token *PasswordResetToken) error {
	return r.db.WithContext(ctx).Create(token).Error
}

// Consume 原子地消费一个重置令牌并返回它所属的 userID。
//
// 用一条带条件的 UPDATE 完成“检查 + 标记已使用”：
// 只有 used_at IS NULL 且未过期的令牌才会被更新，并发请求中只有一个能拿到 RowsAffected=1。
func (r *passwordResetRepository) Consume(ctx context.Context, tokenHash string) (int64, error) {
	now := time.Now()
	var userID int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&PasswordResetToken{}).
			Where("token_hash = ? AND used_at IS NULL AND expires_at > ?", tokenHash, now).
			Update("used_at", now)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrResetTokenNotFound
		}
		return tx.Model(&PasswordResetToken{}).
			Where("token_hash = ?", tokenHash).
			Pluck("user_id", &userID).Error
	})
	if err != nil {
		return 0, err
	}
	return userID, nil
}
```

---

## 6. 解释关键代码

### 6.1 `Rotate` 的原子性

错误的写法是先查再改：

```text
请求 A：查到旧 token 有效
请求 B：查到旧 token 有效
请求 A：吊销旧 token，插入新 token
请求 B：也插入新 token
```

结果一个旧 token 换出了两个新 token。

正确写法是一条带条件的 UPDATE：

```sql
UPDATE refresh_tokens
SET revoked_at = NOW()
WHERE token_hash = ? AND revoked_at IS NULL AND expires_at > NOW();
```

`RowsAffected = 0` 表示旧 token 已经被别人用掉、已吊销或已过期。
这个 UPDATE 和“插入新 token”放在同一个事务里，只有一个请求能成功。

### 6.2 `Consume` 的一次性

```sql
UPDATE password_reset_tokens
SET used_at = NOW()
WHERE token_hash = ? AND used_at IS NULL AND expires_at > NOW();
```

这一条 SQL 同时完成：

- 检查 token 是否存在；
- 检查是否已使用；
- 检查是否过期；
- 标记已使用。

并发请求中只有一个能拿到 `RowsAffected = 1`。

### 6.3 为什么 Repository 只返回领域错误

```go
if errors.Is(err, gorm.ErrRecordNotFound) {
    return nil, ErrRefreshTokenNotFound
}
```

Service 只需要判断：

```go
if errors.Is(err, ErrRefreshTokenNotFound) {
    return ErrInvalidRefreshToken
}
```

Service 不需要知道 GORM、MySQL、`ErrRecordNotFound` 的存在。

---

### 6.4 退出登录为什么幂等

```sql
UPDATE refresh_tokens
SET revoked_at = NOW()
WHERE token_hash = ? AND revoked_at IS NULL;
```

- 第一次退出：`RowsAffected = 1`，token 被吊销；
- 第二次退出：`RowsAffected = 0`，但方法仍然返回 `nil`。

客户端网络超时后重试、用户重复点击“退出”，都不应该报错。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
```

期望：

- `gofmt -l .` 输出为空；
- `go build ./...` 通过。

如果报 `undefined: RefreshTokenRepository`，说明接口没加到 `service.go`；
如果报 `undefined: ErrRefreshTokenNotFound`，说明错误没加到 `errors.go`。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| `Rotate` 先查再改，不用条件 UPDATE | 并发刷新可能换出多个新 token |
| `Consume` 只用 SELECT 检查，不 UPDATE | 同一个重置令牌可以重复使用 |
| 不检查 `expires_at` | 过期 token 仍然可用 |
| Repository 直接返回 `gorm.ErrRecordNotFound` | Service 被迫依赖 GORM |
| 忘记 `WithContext(ctx)` | 请求取消时查询不会中断 |

---

## 9. 下一篇

存储层已经能读写三张表。下一篇 [03 配置与平台](./03-config-and-platform.md)
会加 Refresh Token 有效期配置和开发环境邮件实现。
