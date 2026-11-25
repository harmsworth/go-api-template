# 06 · 服务层：凭据 —— 双 token、刷新、登出、改密吊销

## 1. 这一阶段做什么

这一篇实现“登录态”的核心：

- 注册/登录返回 `access_token + refresh_token`；
- 用 refresh token 换新的一对 token；
- 退出登录时吊销当前 refresh token（幂等）；
- 改密后吊销该用户所有 refresh token；
- 生成随机 refresh token，数据库只存 SHA-256 哈希。

同时做**最小 Handler 边界同步**：Service 方法签名变了，Handler 的接口和调用点必须同步，否则编译不过。

---

## 2. 为什么要做

### 2.1 双 token 的分工

```text
Access Token   短期（1h），访问业务接口
Refresh Token  长期（7d），只用来换新 token
```

Refresh Token 是不透明随机串，数据库只存哈希。这样：

- 数据库泄露也不能直接使用；
- 可以轮换、吊销；
- 用户不用频繁重新登录。

### 2.2 为什么 Refresh 要轮换

每次刷新都生成新的 refresh token，旧的立即失效：

```text
旧 refresh token → 换出 access + 新 refresh
旧 refresh token 再使用 → 401
```

这样即使旧 token 被窃取，也只能用一次。

### 2.3 为什么改密要吊销

密码变了，旧凭据不应该继续续期：

```text
用户改密 → RevokeAllForUser → 旧 refresh token 全部失效
```

### 2.4 依赖谁 / 谁依赖它

```text
TokenIssuer（Access Token）
RefreshTokenRepository（存储 refresh token）
        ↓
Service.Register / Login / Refresh / ChangePassword
        ↓
Handler（接口同步）
```

---

## 3. 手动执行什么命令

```powershell
go build ./...
```

本篇不运行测试（测试统一在第 12 篇补）。

---

## 4. 创建/修改什么文件

```text
修改：internal/user/service.go
修改：internal/user/handler.go（仅接口与调用点同步）
```

---

## 5. 把什么代码写进去

### 5.1 `service.go`：新增 imports

```go
import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"golang.org/x/crypto/bcrypt"
)
```

### 5.2 `service.go`：新增 TokenPair

```go
// TokenPair 是一次凭据颁发的结果：短期的 access token + 长期的 refresh token。
type TokenPair struct {
	AccessToken  string
	RefreshToken string
}
```

### 5.3 `service.go`：CreateUser 默认角色

在 `CreateUser` 里加：

```go
	u := &User{
		Email:        email,
		PasswordHash: hash,
		DisplayName:  displayName,
		Role:         RoleUser,
	}
```

### 5.4 `service.go`：Register / Login 返回 TokenPair

```go
// Register 自助注册：创建用户并直接签发凭据（自动登录）。
func (s *service) Register(ctx context.Context, email, password, displayName string) (*TokenPair, *User, error) {
	u, err := s.CreateUser(ctx, email, password, displayName)
	if err != nil {
		return nil, nil, err
	}
	pair, err := s.issueTokens(ctx, u.ID)
	if err != nil {
		return nil, nil, err
	}
	return pair, u, nil
}

// Login 校验邮箱密码，成功则返回凭据。
// “邮箱不存在”与“密码错误”统一返回 ErrInvalidPassword，不向外部泄露邮箱是否已注册。
func (s *service) Login(ctx context.Context, email, password string) (*TokenPair, *User, error) {
	u, err := s.repo.FindByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, nil, ErrInvalidPassword
		}
		return nil, nil, err
	}
	if !passwordMatches(u.PasswordHash, password) {
		return nil, nil, ErrInvalidPassword
	}
	pair, err := s.issueTokens(ctx, u.ID)
	if err != nil {
		return nil, nil, err
	}
	return pair, u, nil
}
```

### 5.5 `service.go`：新增 Refresh

```go
// Refresh 轮换 refresh token：旧 token 立即失效，同时返回新的 access + refresh token。
func (s *service) Refresh(ctx context.Context, rawToken string) (*TokenPair, *User, error) {
	if rawToken == "" {
		return nil, nil, ErrInvalidRefreshToken
	}

	oldHash := hashToken(rawToken)
	stored, err := s.refreshTokens.FindByHash(ctx, oldHash)
	if err != nil {
		if errors.Is(err, ErrRefreshTokenNotFound) {
			return nil, nil, ErrInvalidRefreshToken
		}
		return nil, nil, err
	}
	if stored.RevokedAt != nil || !time.Now().Before(stored.ExpiresAt) {
		return nil, nil, ErrInvalidRefreshToken
	}

	u, err := s.repo.FindByID(ctx, stored.UserID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, nil, ErrInvalidRefreshToken
		}
		return nil, nil, err
	}

	access, err := s.tokens.Issue(u.ID)
	if err != nil {
		return nil, nil, err
	}
	newRaw, newHash, err := newOpaqueToken()
	if err != nil {
		return nil, nil, err
	}
	next := &RefreshToken{
		UserID:    u.ID,
		TokenHash: newHash,
		ExpiresAt: time.Now().Add(s.refreshTTL),
	}
	if err := s.refreshTokens.Rotate(ctx, oldHash, next); err != nil {
		if errors.Is(err, ErrRefreshTokenNotFound) {
			return nil, nil, ErrInvalidRefreshToken
		}
		return nil, nil, err
	}
	return &TokenPair{AccessToken: access, RefreshToken: newRaw}, u, nil
}
```

### 5.6 `service.go`：新增 Logout

```go
// Logout 吊销客户端当前持有的 refresh token。
// 重复调用也返回成功，方便客户端在网络异常后重试。
func (s *service) Logout(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	return s.refreshTokens.RevokeByHash(ctx, hashToken(rawToken))
}
```

### 5.7 `service.go`：新增 issueTokens 与 token 工具

```go
// issueTokens 签发 access token，并生成、持久化一个 refresh token。
func (s *service) issueTokens(ctx context.Context, userID int64) (*TokenPair, error) {
	access, err := s.tokens.Issue(userID)
	if err != nil {
		return nil, err
	}
	rawToken, tokenHash, err := newOpaqueToken()
	if err != nil {
		return nil, err
	}
	token := &RefreshToken{
		UserID:    userID,
		TokenHash: tokenHash,
		ExpiresAt: time.Now().Add(s.refreshTTL),
	}
	if err := s.refreshTokens.Create(ctx, token); err != nil {
		return nil, err
	}
	return &TokenPair{AccessToken: access, RefreshToken: rawToken}, nil
}

// newOpaqueToken 生成 32 字节随机 token，返回原始值与 SHA-256 哈希。
// 原始值只给客户端，数据库只保存哈希。
func newOpaqueToken() (rawToken, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)
	return rawToken, hashToken(rawToken), nil
}

func hashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}
```

### 5.8 `service.go`：ChangePassword 最终签名 + 吊销

```go
// ChangePassword 校验当前密码后设置新密码。
// 这一操作只允许本人执行，管理员也不能绕过 currentPassword 改别人的密码。
func (s *service) ChangePassword(ctx context.Context, actorID, targetID int64, currentPassword, newPassword string) error {
	if actorID != targetID {
		return ErrPermissionDenied
	}
	u, err := s.repo.FindByID(ctx, targetID)
	if err != nil {
		return err
	}
	if !passwordMatches(u.PasswordHash, currentPassword) {
		return ErrInvalidPassword
	}
	hash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	u.PasswordHash = hash
	if err := s.repo.Update(ctx, u); err != nil {
		return err
	}
	// 密码变了，之前签发的 refresh token 全部作废，避免旧凭据继续续期。
	return s.refreshTokens.RevokeAllForUser(ctx, u.ID)
}
```

### 5.9 Handler 边界同步：Service 接口

在 `handler.go` 的 `Service` 接口里改：

```go
	Register(ctx context.Context, email, password, displayName string) (*TokenPair, *User, error)
	Login(ctx context.Context, email, password string) (*TokenPair, *User, error)
	Refresh(ctx context.Context, refreshToken string) (*TokenPair, *User, error)
	Logout(ctx context.Context, refreshToken string) error
	ChangePassword(ctx context.Context, actorID, targetID int64, currentPassword, newPassword string) error
```

`UpdateUser` / `DeleteUser` / `ListUsers` 本篇先保持原签名，第 08/09 篇再改。

### 5.10 Handler 边界同步：tokenResponse

```go
// tokenResponse 把领域层的一组凭据转换成协议响应。
func tokenResponse(pair *TokenPair, u *User) *userv1.TokenResponse {
	return &userv1.TokenResponse{
		AccessToken:  pair.AccessToken,
		RefreshToken: pair.RefreshToken,
		User:         userToProto(u),
	}
}
```

### 5.11 Handler 边界同步：Register / Login

```go
	pair, u, err := h.service.Register(c.Request.Context(), req.Email, req.Password, req.DisplayName)
	if err != nil {
		h.mapError(c, err)
		return
	}
	writeProto(c, http.StatusOK, tokenResponse(pair, u))
```

`Login` 同理，把 `token, u, err := ...` 换成 `pair, u, err := ...`，响应改成 `tokenResponse(pair, u)`。

### 5.12 Handler 边界同步：actorAndTarget

```go
// actorAndTarget 取出调用者 ID（JWT）与目标资源 ID（URL 路径）。
//
// 这里只负责“取数 + 校验路径格式”，不做权限判断；
// 权限判断在 Service 层完成。
func actorAndTarget(c *gin.Context) (actorID, targetID int64, ok bool) {
	actorID, ok = UserIDFrom(c)
	if !ok {
		slog.Error("受保护路由缺少 userID，检查路由是否挂载了 JWTAuth", "path", c.FullPath())
		writeError(c, http.StatusInternalServerError, "INTERNAL", "internal error")
		return 0, 0, false
	}

	targetID, err := parseResourceID(resourceName(c.Param("id")))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid user name")
		return 0, 0, false
	}
	return actorID, targetID, true
}
```

### 5.13 Handler 边界同步：ChangePassword

```go
	actorID, targetID, ok := actorAndTarget(c)
	if !ok {
		return
	}
	if err := h.service.ChangePassword(c.Request.Context(), actorID, targetID, req.CurrentPassword, req.NewPassword); err != nil {
		h.mapError(c, err)
		return
	}
	writeProto(c, http.StatusOK, &emptypb.Empty{})
```

### 5.14 Handler 边界同步：mapError

```go
	case errors.Is(err, ErrPermissionDenied):
		writeError(c, http.StatusForbidden, "PERMISSION_DENIED", "permission denied")
	case errors.Is(err, ErrInvalidRefreshToken):
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "invalid refresh token")
```

`ErrInvalidRefreshToken` 的 Refresh Handler 在第 10 篇加；这里先把映射准备好。

---

## 6. 解释关键代码

### 6.1 refresh token 为什么只存哈希

```go
rawToken = base64.RawURLEncoding.EncodeToString(buf)
return rawToken, hashToken(rawToken), nil
```

- `rawToken` 返回给客户端；
- `hashToken(rawToken)` 存数据库。

数据库泄露时，攻击者拿到的是 SHA-256 哈希，不能反推出原始 token。

### 6.2 为什么刷新要用事务

`Rotate` 在 Repository 里用一个事务完成：

```sql
UPDATE refresh_tokens SET revoked_at = NOW()
WHERE token_hash = ? AND revoked_at IS NULL AND expires_at > NOW();
```

`RowsAffected = 0` 就说明旧 token 已被用掉/吊销/过期。
并发刷新时只有一个请求能成功。

### 6.3 为什么 `ChangePassword` 参数变成 actorID / targetID

原来只传目标 id：

```go
ChangePassword(ctx, id, current, new)
```

现在要区分“谁在操作”和“操作谁”：

```go
ChangePassword(ctx, actorID, targetID, current, new)
```

- `actorID` 来自 JWT；
- `targetID` 来自 URL；
- `actorID != targetID` 直接 403。

管理员也不能改别人密码，所以这里没有 admin 分支。

### 6.4 为什么 Handler 只做“最小同步”

Service 接口定义在 Handler 里。Service 方法签名一变，Handler 的接口和调用点必须同步，否则：

```text
cannot use service (variable of type *service) as Service value...
```

但完整的 Refresh 端点、错误码、响应格式留到第 10 篇 Handler 章节讲。
这里只保证“编译通过 + 已有端点行为正确”。

---

### 6.5 为什么 Logout 是幂等操作

退出登录只做一件事：

```go
return s.refreshTokens.RevokeByHash(ctx, hashToken(rawToken))
```

`RevokeByHash` 的条件是 `revoked_at IS NULL`：

- 第一次退出：更新成功；
- 第二次退出：`RowsAffected = 0`，但 Repository 仍然返回 `nil`。

这样客户端网络超时后重试、用户重复点击“退出”，都不会收到错误。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
```

期望：

- `gofmt -l .` 为空；
- `go build ./...` 通过；
- `handler.go` 的 `Service` 接口里能看到 `*TokenPair`、`Refresh` 和 `Logout`。

如果报 `not enough return values`，说明 Register/Login 的 Handler 还没改；
如果报 `undefined: actorAndTarget`，说明 5.12 没加。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 数据库存原始 refresh token | 数据库泄露即可冒用 |
| 刷新时原样返回旧 refresh token | 没有轮换，泄露窗口等于 refresh 有效期 |
| 先查再改，不用 `Rotate` 事务 | 并发刷新可能换出多个 token |
| 改密后不吊销 refresh token | 旧凭据还能继续续期 |
| 只改 Service，不改 Handler 接口 | 项目编译失败 |
| Refresh Handler 提前挂在受保护路由 | access token 过期后无法刷新 |

---

## 9. 下一篇

凭据已经能签发和轮换。下一篇 [07 服务层：密码重置](./07-service-password-reset.md)
会实现“忘记密码”的一次性令牌和邮件发送。
