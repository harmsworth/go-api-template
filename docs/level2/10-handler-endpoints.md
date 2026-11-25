# 10 · Handler 端点 —— Refresh、Logout、密码重置与错误映射

## 1. 这一阶段做什么

补上四个公开端点的 Handler：

- `POST /auth/refresh`
- `POST /auth/logout`
- `POST /auth/request-password-reset`
- `POST /auth/reset-password`

同时确认 `mapError` 覆盖了所有 Level 2 领域错误。

路由注册留到第 11 篇。

---

## 2. 为什么要做

### 2.1 为什么 Refresh 必须公开

用户调用刷新时，Access Token 可能已经过期：

```text
Authorization: Bearer <过期 access token>  ← 不能要求这个
Body: { "refreshToken": "..." }            ← 只靠 refresh token
```

如果 `/auth/refresh` 挂在 `protected` 组，Access Token 过期后就无法刷新，
Refresh Token 机制失效。

退出登录同理：只靠 body 里的 refresh token 就能吊销当前凭据，
不要求 access token 仍然有效。

### 2.2 为什么重置接口必须公开

忘记密码的用户本来就没有有效 Access Token。

### 2.3 状态码约定

| 端点 | 成功码 | 原因 |
| ---- | ------ | ---- |
| `/auth/register` | 200 | 凭据颁发，不是资源创建 |
| `/auth/login` | 200 | 凭据颁发 |
| `/auth/refresh` | 200 | 凭据颁发 |
| `/auth/logout` | 200 | 动作执行，幂等 |
| `/auth/request-password-reset` | 200 | 动作执行，且防邮箱枚举 |
| `/auth/reset-password` | 200 | 动作执行 |

### 2.4 依赖谁 / 谁依赖它

```text
Service.Refresh / Logout / RequestPasswordReset / ResetPassword（06/07 篇）
        ↓
Handler 四个方法
        ↓
Router（第 11 篇）
```

---

## 3. 手动执行什么命令

```powershell
go build ./...
```

---

## 4. 创建/修改什么文件

```text
修改：internal/user/handler.go
```

---

## 5. 把什么代码写进去

### 5.1 确认 Service 接口

`handler.go` 的 `Service` 接口里应当已经有：

```go
	Refresh(ctx context.Context, refreshToken string) (*TokenPair, *User, error)
	Logout(ctx context.Context, refreshToken string) error
	RequestPasswordReset(ctx context.Context, email string) error
	ResetPassword(ctx context.Context, token, newPassword string) error
```

如果没有，补上。实现已经在 06/07 篇写好。

### 5.2 新增 Refresh Handler

```go
// Refresh POST /v1/auth/refresh
// 用 refresh token 换取新的 access token；旧 refresh token 在轮换后立即失效。
func (h *Handler) Refresh(c *gin.Context) {
	var req userv1.RefreshTokenRequest
	if !h.bind(c, &req) {
		return
	}
	if !h.validate(c, &req) {
		return
	}
	pair, u, err := h.service.Refresh(c.Request.Context(), req.RefreshToken)
	if err != nil {
		h.mapError(c, err)
		return
	}
	writeProto(c, http.StatusOK, tokenResponse(pair, u))
}
```

### 5.3 新增 Logout Handler

```go
// Logout POST /v1/auth/logout
// 吊销客户端当前持有的 refresh token；重复调用也返回成功。
func (h *Handler) Logout(c *gin.Context) {
	var req userv1.LogoutRequest
	if !h.bind(c, &req) {
		return
	}
	if !h.validate(c, &req) {
		return
	}
	if err := h.service.Logout(c.Request.Context(), req.RefreshToken); err != nil {
		h.mapError(c, err)
		return
	}
	writeProto(c, http.StatusOK, &emptypb.Empty{})
}
```

### 5.4 新增 RequestPasswordReset Handler

```go
// RequestPasswordReset POST /v1/auth/request-password-reset
// 无论邮箱是否存在都返回 200，避免调用方枚举已注册邮箱。
func (h *Handler) RequestPasswordReset(c *gin.Context) {
	var req userv1.RequestPasswordResetRequest
	if !h.bind(c, &req) {
		return
	}
	if !h.validate(c, &req) {
		return
	}
	if err := h.service.RequestPasswordReset(c.Request.Context(), req.Email); err != nil {
		h.mapError(c, err)
		return
	}
	writeProto(c, http.StatusOK, &emptypb.Empty{})
}
```

### 5.5 新增 ResetPassword Handler

```go
// ResetPassword POST /v1/auth/reset-password
// 用邮件里的一次性 token 设置新密码。
func (h *Handler) ResetPassword(c *gin.Context) {
	var req userv1.ResetPasswordRequest
	if !h.bind(c, &req) {
		return
	}
	if !h.validate(c, &req) {
		return
	}
	if err := h.service.ResetPassword(c.Request.Context(), req.Token, req.NewPassword); err != nil {
		h.mapError(c, err)
		return
	}
	writeProto(c, http.StatusOK, &emptypb.Empty{})
}
```

### 5.6 补齐 mapError

确认 `mapError` 包含：

```go
	case errors.Is(err, ErrInvalidPageToken):
		writeError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid page token")
	case errors.Is(err, ErrInvalidSort):
		writeError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid sort")
	case errors.Is(err, ErrPermissionDenied):
		writeError(c, http.StatusForbidden, "PERMISSION_DENIED", "permission denied")
	case errors.Is(err, ErrInvalidRefreshToken):
		writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "invalid refresh token")
	case errors.Is(err, ErrInvalidResetToken):
		writeError(c, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid or expired reset token")
```

### 5.7 复核已有 Handler

确认：

- `Register` / `Login` 使用 `tokenResponse(pair, u)`；
- `ListUsers` 传 `pageSize` / `pageToken` / `email` / `displayName` / `sort` / `desc`；
- `UpdateUser` / `DeleteUser` / `ChangePassword` 使用 `actorAndTarget`；
- `userToProto` 输出 `Role`。

---

## 6. 解释关键代码

### 6.1 Refresh 返回新的一对 token

```go
pair, u, err := h.service.Refresh(...)
writeProto(c, http.StatusOK, tokenResponse(pair, u))
```

响应里同时有：

```json
{
  "accessToken": "新的 JWT",
  "refreshToken": "新的不透明串",
  "user": { ... }
}
```

旧 refresh token 在 Service 的 `Rotate` 里已经失效。

### 6.2 请求重置不返回 token

```go
writeProto(c, http.StatusOK, &emptypb.Empty{})
```

响应体是空的。token 只通过邮件发送，不能出现在 HTTP 响应里，
否则任何调用方都能直接重置别人的密码。

### 6.3 重置接口的错误

| 错误 | 状态码 |
| ---- | ------ |
| token 为空 / 不存在 / 已用 / 过期 | 400 `INVALID_ARGUMENT` |
| 新密码长度不合法 | 400 `INVALID_ARGUMENT`（protovalidate） |
| 数据库错误 | 500 `INTERNAL` |

### 6.4 错误映射原则

Service 只返回领域错误：

```go
ErrInvalidRefreshToken
ErrInvalidResetToken
ErrPermissionDenied
ErrInvalidPageToken
ErrInvalidSort
```

Handler 统一把它们翻译成 HTTP 状态码，客户端只需要看 `error.code`。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
```

期望：

- `gofmt -l .` 为空；
- `go build ./...` 通过；
- `handler.go` 里有 `Refresh`、`Logout`、`RequestPasswordReset`、`ResetPassword` 四个方法；
- `mapError` 里有 refresh/reset 两个错误分支。

如果报 `undefined: userv1.RefreshTokenRequest`，回到第 04 篇执行 `buf generate`。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 把 `/auth/refresh` 放进受保护路由 | access token 过期后无法刷新 |
| 请求重置返回 reset token | 令牌直接暴露，邮件失去意义 |
| 未知邮箱返回 404 | 邮箱枚举 |
| 忘记 `mapError` 的 401/400 分支 | 领域错误变成 500 |
| 在 Handler 里重新生成 token | 业务逻辑绕过 Service，轮换/吊销失效 |
| 忘记 `h.validate` | 非法请求进入 Service |

---

## 9. 下一篇

Handler 端点已经齐了。下一篇 [11 路由与组装](./11-router-and-main.md)
会把三个公开路由注册到 Gin，并复核 main 的最终装配。
