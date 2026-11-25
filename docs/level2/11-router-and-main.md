# 11 · 路由与组装 —— 把新端点挂上网

## 1. 这一阶段做什么

把三个新 Handler 注册到 Gin，并复核 `cmd/server/main.go` 的最终装配：

- `/auth/refresh`
- `/auth/request-password-reset`
- `/auth/reset-password`

`main.go` 的依赖已经在第 05 篇接好，本篇只做复核和路由注册。

---

## 2. 为什么要做

### 2.1 路由是 HTTP 运行时

proto 只描述“有哪些接口”，真正决定 URL 的是 `internal/app/router.go`：

```text
proto:    rpc Refresh(...)
router:   POST /api/v1/auth/refresh → h.Refresh
```

两者需要人工保持一致。

### 2.2 哪些放公开组

| 端点 | 组 | 原因 |
| ---- | -- | ---- |
| `/auth/register` | 公开 | 还没登录 |
| `/auth/login` | 公开 | 还没登录 |
| `/auth/refresh` | 公开 | access token 可能已过期 |
| `/auth/logout` | 公开 | 只靠 refresh token 退出，access token 可能已过期 |
| `/auth/request-password-reset` | 公开 | 忘记密码 |
| `/auth/reset-password` | 公开 | 忘记密码 |
| `/users`、`/users/:id` | 受保护 | 需要登录 |
| `/users/:id/password` | 受保护 | 仅本人 |

### 2.3 依赖谁 / 谁依赖它

```text
Handler（第 10 篇）
        ↓
Router
        ↓
main.go 组装 Server
```

---

## 3. 手动执行什么命令

```powershell
go build ./...
make run
```

---

## 4. 创建/修改什么文件

```text
修改：internal/app/router.go
复核：cmd/server/main.go
```

---

## 5. 把什么代码写进去

### 5.1 修改 `internal/app/router.go`

```go
	// 公开接口：创建、注册、登录、刷新凭据、退出登录、密码重置。
	// 刷新/退出/密码重置都不需要 access token（此时 access token 可能已过期）。
	v1.POST("/users", h.CreateUser)
	v1.POST("/auth/register", h.Register)
	v1.POST("/auth/login", h.Login)
	v1.POST("/auth/refresh", h.Refresh)
	v1.POST("/auth/logout", h.Logout)
	v1.POST("/auth/request-password-reset", h.RequestPasswordReset)
	v1.POST("/auth/reset-password", h.ResetPassword)

	// 受保护接口：需要 JWT。
	protected := v1.Group("")
	protected.Use(auth)
	{
		protected.GET("/users", h.ListUsers)
		protected.GET("/users/:id", h.GetUser)
		protected.PATCH("/users/:id", h.UpdateUser)
		protected.DELETE("/users/:id", h.DeleteUser)
		protected.POST("/users/:id/password", h.ChangePassword)
	}
```

### 5.2 复核 `cmd/server/main.go`

最终组装应当是：

```go
	// 3. 创建 JWT Manager。
	jwtManager := jwt.New(cfg.JWT.Secret, time.Duration(cfg.JWT.TTLHours)*time.Hour, cfg.JWT.Issuer)

	// 4. 组装 User Feature：repo → service → handler。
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
	if err != nil {
		slog.Error("初始化 handler 失败", "err", err)
		os.Exit(1)
	}

	// 5. 创建路由与 Server。
	auth := user.JWTAuth(jwtManager)
	router := app.NewRouter(handler, auth)
	server := app.NewServer(cfg.Server.Addr, router)
```

imports 里应当有：

```go
	"go-api-template/internal/platform/mail"
```

---

## 6. 解释关键代码

### 6.1 为什么 Refresh / Logout 不能挂 `protected`

```text
protected.Use(auth)
```

`auth` 会解析 `Authorization: Bearer <access token>`。
刷新/退出时 access token 可能已经过期，解析失败就会 401，客户端永远换不到新 token 或退不出去。

所以 Refresh / Logout 只读 body 里的 `refreshToken`，放在公开组。

### 6.2 为什么重置端点不能挂 `protected`

忘记密码的用户没有有效 access token，必须公开。

### 6.3 组装顺序为什么不能乱

```text
db
  ↓
repositories（需要 db）
  ↓
service（需要 repositories + jwt + mail）
  ↓
handler（需要 service）
  ↓
router（需要 handler + auth）
  ↓
server
```

每个构造函数都依赖前一个产物，顺序错了会编译失败或运行时空指针。

### 6.4 为什么不用 Wire

依赖只有一条链，`main.go` 十几行就能写完，手写更直观。
等依赖图复杂到难以维护时再考虑 Wire（见 `docs/next-step.md` Level 5）。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
make run
```

期望：

- 构建通过；
- 服务启动后日志里有：

```text
POST /api/v1/auth/refresh
POST /api/v1/auth/logout
POST /api/v1/auth/request-password-reset
POST /api/v1/auth/reset-password
```

可以用健康检查确认服务活着：

```powershell
curl.exe http://localhost:8080/healthz
```

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 把 refresh 放进 `protected` | access token 过期后无法刷新 |
| 把 reset 放进 `protected` | 忘记密码的用户无法调用 |
| 忘记注册路由 | 请求命中 Gin 的 404 |
| main 少构造一个 Repository | Service 运行时空指针 |
| 路由路径和 proto/文档不一致 | 客户端按文档调用会 404 |

---

## 9. 下一篇

代码已经能跑。下一篇 [12 测试](./12-tests.md)
会补齐 fake、Handler 测试和真实 MySQL 集成测试。
