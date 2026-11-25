# 07 · 服务层：密码重置 —— 一次性令牌与邮件

## 1. 这一阶段做什么

这一篇实现“忘记密码”的业务：

- 请求重置：生成一次性令牌，保存哈希，发送邮件；
- 确认重置：消费令牌，设置新密码，吊销旧 refresh token；
- 邮箱不存在也返回成功，避免枚举。

只改 Service，不新增 Handler（Handler 在第 10 篇加）。

---

## 2. 为什么要做

### 2.1 重置流程

```text
用户提交邮箱
  ↓
生成随机 token（原始串发邮件，哈希存数据库）
  ↓
用户带 token + 新密码调用确认接口
  ↓
原子消费 token → 更新密码 → 吊销旧 refresh token
```

### 2.2 三个安全约束

| 约束 | 原因 |
| ---- | ---- |
| 邮箱不存在也返回 200 | 防止攻击者枚举已注册邮箱 |
| 只存 SHA-256 哈希 | 数据库泄露不能直接使用 token |
| 一次性 + 30 分钟过期 | 防止 token 被长期复用 |

### 2.3 依赖谁 / 谁依赖它

```text
PasswordResetRepository（第 02 篇）
MailSender（第 05 篇定义）
RefreshTokenRepository（改密后吊销）
        ↓
RequestPasswordReset / ResetPassword
```

---

## 3. 手动执行什么命令

```powershell
go build ./...
```

测试在第 12 篇统一补。

---

## 4. 创建/修改什么文件

```text
修改：internal/user/service.go
修改：internal/user/handler.go（只补 Service 接口方法）
```

---

## 5. 把什么代码写进去

### 5.1 新增常量

在常量区加：

```go
	// resetTokenTTL 是密码重置令牌的有效期。
	resetTokenTTL = 30 * time.Minute
```

### 5.2 新增 RequestPasswordReset

```go
// RequestPasswordReset 为指定邮箱生成一次性重置令牌并发送邮件。
// 邮箱不存在时也返回成功，避免调用方枚举已注册邮箱。
func (s *service) RequestPasswordReset(ctx context.Context, email string) error {
	u, err := s.repo.FindByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil
		}
		return err
	}

	rawToken, tokenHash, err := newOpaqueToken()
	if err != nil {
		return err
	}
	token := &PasswordResetToken{
		UserID:    u.ID,
		TokenHash: tokenHash,
		ExpiresAt: time.Now().Add(resetTokenTTL),
	}
	if err := s.resetTokens.Create(ctx, token); err != nil {
		return err
	}
	return s.mail.SendPasswordReset(ctx, u.Email, rawToken)
}
```

**重点**：`ErrUserNotFound` 分支直接 `return nil`，不是 404。

### 5.3 新增 ResetPassword

```go
// ResetPassword 用一次性令牌设置新密码。
func (s *service) ResetPassword(ctx context.Context, rawToken, newPassword string) error {
	if rawToken == "" {
		return ErrInvalidResetToken
	}

	hash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	userID, err := s.resetTokens.Consume(ctx, hashToken(rawToken))
	if err != nil {
		if errors.Is(err, ErrResetTokenNotFound) {
			return ErrInvalidResetToken
		}
		return err
	}

	u, err := s.repo.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	u.PasswordHash = hash
	if err := s.repo.Update(ctx, u); err != nil {
		return err
	}
	// 密码重置通常发生在账号可能已泄露时，必须让旧 refresh token 同步失效。
	return s.refreshTokens.RevokeAllForUser(ctx, u.ID)
}
```

### 5.4 Handler Service 接口补两个方法

在 `handler.go` 的 `Service` 接口里加：

```go
	RequestPasswordReset(ctx context.Context, email string) error
	ResetPassword(ctx context.Context, token, newPassword string) error
```

这一步只是让接口完整，Handler 实现留到第 10 篇。

---

## 6. 解释关键代码

### 6.1 为什么先算 bcrypt 再消费 token

```go
hash, err := hashPassword(newPassword)
...
userID, err := s.resetTokens.Consume(ctx, hashToken(rawToken))
```

如果 bcrypt 失败（正常情况下不会，因为契约限制 8~72 字节），token 还没被消费，用户可以重试。
如果先消费再 bcrypt，失败后 token 就废了。

### 6.2 为什么 `Consume` 返回 userID

```go
userID, err := s.resetTokens.Consume(ctx, hashToken(rawToken))
```

令牌表里只存哈希和 user_id。消费成功后返回 user_id，Service 才能找到用户、更新密码。

### 6.3 为什么重置后要吊销 refresh token

账号可能已经泄露，攻击者手里可能还有旧 refresh token。
重置密码后必须：

```go
return s.refreshTokens.RevokeAllForUser(ctx, u.ID)
```

否则攻击者还能继续续期。

### 6.4 为什么未知邮箱不报错

```go
if errors.Is(err, ErrUserNotFound) {
    return nil
}
```

如果返回 404，攻击者可以批量试探哪些邮箱已注册。
统一返回成功，接口响应不泄露邮箱状态。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
```

期望：

- `gofmt -l .` 为空；
- `go build ./...` 通过；
- `service.go` 里能看到 `resetTokenTTL`、`RequestPasswordReset`、`ResetPassword`；
- `handler.go` 的 Service 接口里有这两个方法。

如果报 `s.mail undefined`，回到第 05 篇检查 `service` 结构和 `NewService`。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 未知邮箱返回 404 | 攻击者可以枚举邮箱 |
| 数据库存原始 token | 数据库泄露即可重置任意账号 |
| 先查再改，不用条件 UPDATE | 并发请求可重复使用同一 token |
| 不检查 `expires_at` | 旧邮件里的 token 永久有效 |
| 重置后不吊销 refresh token | 攻击者仍可续期 |
| 在响应里返回 reset token | 邮件失去意义，令牌直接暴露 |

---

## 9. 下一篇

密码重置服务已经完成。下一篇 [08 查询层](./08-query-layer.md)
会一次性改造分页、过滤、排序的 Repository、Service 和 Handler 调用点。
