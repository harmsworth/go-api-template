# 12 · 测试 —— 单元、Handler、集成三层

## 1. 这一阶段做什么

补齐 Level 2 的三类测试：

| 文件 | 测试对象 | 依赖 |
| ---- | -------- | ---- |
| `service_test.go` | Service 业务规则 | 内存 fake |
| `handler_test.go` | Handler + 中间件 + 路由 | `httptest` |
| `repository_integration_test.go` | Repository + 真实 MySQL | `MYSQL_TEST_DSN` |

目标是让前面所有改动都有自动化证据，而不是只靠 curl 手工验证。

---

## 2. 为什么要做

### 2.1 三层测试的分工

- **Service**：双 token、轮换、一次性重置、分页/过滤/排序、角色授权；
- **Handler**：状态码、错误码、无副作用、401/403/500；
- **Repository**：真实 SQL 的 keyset、过滤、排序、令牌轮换/消费。

### 2.2 为什么用手写 fake

依赖接口都很小，手写 fake 比引入 mockgen 更直观：

```text
fakeRepository
fakeRefreshTokenRepository
fakePasswordResetRepository
fakeTokenIssuer
fakeMailSender
```

### 2.3 依赖谁 / 谁依赖它

测试与被测代码同包 `package user`，可以直接使用未导出类型和构造函数。

---

## 3. 手动执行什么命令

```powershell
go test ./...
```

有 MySQL 时：

```powershell
$env:MYSQL_TEST_DSN = "root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27"
go test ./internal/user/ -run "TestUserRepository|TestTokenRepositories" -v
```

---

## 4. 创建/修改什么文件

```text
修改：internal/user/service_test.go
修改：internal/user/handler_test.go
修改：internal/user/repository_integration_test.go
```

---

## 5. 把什么代码写进去

### 5.1 `service_test.go`：更新 fakeRepository.List

Service 已经改成 `List(ctx, ListQuery)`，fake 也要跟着改。

需要实现：

- 过滤：`Email` / `DisplayName`（非空时按 AND 叠加）；
- 排序：`OrderField` / `OrderDesc`；
- keyset：`After` 锚点；
- `Limit`。

关键结构：

```go
func (f *fakeRepository) List(_ context.Context, query ListQuery) ([]*User, error) {
	all := ... // 从 map 取出所有 User 的副本

	if query.Email != "" {
		// 按 email 精确过滤
	}
	if query.DisplayName != "" {
		// 按 display_name 精确过滤
	}

	sort.SliceStable(all, func(i, j int) bool {
		c := compareFieldForTest(all[i], all[j], query.OrderField)
		if c == 0 {
			c = cmp.Compare(all[i].ID, all[j].ID)
		}
		if query.OrderDesc {
			return c > 0
		}
		return c < 0
	})

	if query.After != nil {
		// 找到第一个严格位于锚点之后的记录
	}

	if query.Limit >= 0 && len(all) > query.Limit {
		all = all[:query.Limit]
	}
	return all, nil
}
```

辅助函数：

```go
func compareFieldForTest(a, b *User, field string) int
func compareCursorForTest(u *User, cursor *Cursor, field string) int
func sortValueForTest(u *User, field string) string
```

完整实现可以参考当前 `internal/user/service_test.go`，核心是：

- 字符串比较用 `strings.Compare`；
- id 比较用 `cmp.Compare`；
- 时间比较用 `time.Time.Compare`；
- 锚点比较时先比排序值，再比 id。

### 5.2 新增 refresh token fake

```go
type fakeRefreshTokenRepository struct {
	tokens map[string]*RefreshToken
	nextID int64
}

func newFakeRefreshTokenRepository() *fakeRefreshTokenRepository {
	return &fakeRefreshTokenRepository{tokens: map[string]*RefreshToken{}}
}

func (f *fakeRefreshTokenRepository) Create(_ context.Context, token *RefreshToken) error {
	f.nextID++
	clone := *token
	clone.ID = f.nextID
	f.tokens[clone.TokenHash] = &clone
	token.ID = clone.ID
	return nil
}

func (f *fakeRefreshTokenRepository) FindByHash(_ context.Context, tokenHash string) (*RefreshToken, error) {
	token, ok := f.tokens[tokenHash]
	if !ok {
		return nil, ErrRefreshTokenNotFound
	}
	clone := *token
	return &clone, nil
}

func (f *fakeRefreshTokenRepository) Rotate(_ context.Context, oldHash string, next *RefreshToken) error {
	old, ok := f.tokens[oldHash]
	if !ok {
		return ErrRefreshTokenNotFound
	}
	now := time.Now()
	if old.RevokedAt != nil || !now.Before(old.ExpiresAt) {
		return ErrRefreshTokenNotFound
	}
	old.RevokedAt = &now

	f.nextID++
	clone := *next
	clone.ID = f.nextID
	f.tokens[clone.TokenHash] = &clone
	next.ID = clone.ID
	return nil
}

func (f *fakeRefreshTokenRepository) RevokeByHash(_ context.Context, tokenHash string) error {
	token, ok := f.tokens[tokenHash]
	if !ok {
		return nil
	}
	if token.RevokedAt == nil {
		now := time.Now()
		token.RevokedAt = &now
	}
	return nil
}

func (f *fakeRefreshTokenRepository) RevokeAllForUser(_ context.Context, userID int64) error {
	now := time.Now()
	for _, token := range f.tokens {
		if token.UserID == userID && token.RevokedAt == nil {
			token.RevokedAt = &now
		}
	}
	return nil
}
```

### 5.3 新增 password reset / mail fake

```go
type fakePasswordResetRepository struct {
	tokens map[string]*PasswordResetToken
	nextID int64
}

func (f *fakePasswordResetRepository) Create(_ context.Context, token *PasswordResetToken) error {
	f.nextID++
	clone := *token
	clone.ID = f.nextID
	f.tokens[clone.TokenHash] = &clone
	token.ID = clone.ID
	return nil
}

func (f *fakePasswordResetRepository) Consume(_ context.Context, tokenHash string) (int64, error) {
	token, ok := f.tokens[tokenHash]
	if !ok {
		return 0, ErrResetTokenNotFound
	}
	now := time.Now()
	if token.UsedAt != nil || !now.Before(token.ExpiresAt) {
		return 0, ErrResetTokenNotFound
	}
	token.UsedAt = &now
	return token.UserID, nil
}

type fakeMailSender struct {
	to    string
	token string
	err   error
}

func (m *fakeMailSender) SendPasswordReset(_ context.Context, to, token string) error {
	m.to = to
	m.token = token
	return m.err
}
```

### 5.4 更新 testEnv

```go
type testEnv struct {
	svc     Service
	repo    *fakeRepository
	refresh *fakeRefreshTokenRepository
	reset   *fakePasswordResetRepository
	mail    *fakeMailSender
}

func newTestEnv() *testEnv {
	repo := newFakeRepository()
	refresh := newFakeRefreshTokenRepository()
	reset := newFakePasswordResetRepository()
	mail := &fakeMailSender{}
	return &testEnv{
		svc:     NewService(repo, refresh, reset, fakeTokenIssuer{}, mail, time.Hour),
		repo:    repo,
		refresh: refresh,
		reset:   reset,
		mail:    mail,
	}
}
```

### 5.5 Service 必测清单

至少覆盖：

- `TestServiceRegisterSuccess`：返回双 token、默认 `RoleUser`；
- `TestServiceRegisterDuplicateEmail`：重复邮箱；
- `TestServiceLoginSuccess` / `TestServiceLoginWrongPassword`；
- `TestServiceChangePassword`：改密后旧 refresh token 失效；
- `TestServiceListUsersPagination`：opaque token、翻页、非法 token；
- `TestServiceListUsersFilterAndOrder`：过滤、排序、非法字段、跨排序 token；
- `TestServiceRefreshTokenRotation`：轮换、旧 token 失效；
- `TestServiceLogout`：退出后旧 refresh token 失效、重复退出幂等成功；
- `TestServicePasswordReset`：未知邮箱、发送 token、重置、重复使用、旧 refresh 失效；
- `TestServiceRoleAuthorization`：普通用户 403、admin 成功、admin 改密 403。

### 5.6 `handler_test.go`：新测试环境

`newTestRouter` 应该构造最终 Service 和全部路由：

```go
func newTestRouter(t *testing.T) (*gin.Engine, *testEnv) {
	gin.SetMode(gin.TestMode)

	repo := newFakeRepository()
	refresh := newFakeRefreshTokenRepository()
	reset := newFakePasswordResetRepository()
	mail := &fakeMailSender{}
	jwtManager := jwt.New("test-secret", time.Hour, "test")
	svc := NewService(repo, refresh, reset, jwtManager, mail, time.Hour)

	h, err := NewHandler(svc)
	if err != nil {
		t.Fatalf("初始化 Handler 失败: %v", err)
	}

	r := gin.New()
	r.POST("/api/v1/users", h.CreateUser)
	r.POST("/api/v1/auth/register", h.Register)
	r.POST("/api/v1/auth/login", h.Login)
	r.POST("/api/v1/auth/refresh", h.Refresh)
	r.POST("/api/v1/auth/logout", h.Logout)
	r.POST("/api/v1/auth/request-password-reset", h.RequestPasswordReset)
	r.POST("/api/v1/auth/reset-password", h.ResetPassword)

	auth := JWTAuth(jwtManager)
	protected := r.Group("/api/v1")
	protected.Use(auth)
	{
		protected.GET("/users", h.ListUsers)
		protected.GET("/users/:id", h.GetUser)
		protected.PATCH("/users/:id", h.UpdateUser)
		protected.DELETE("/users/:id", h.DeleteUser)
		protected.POST("/users/:id/password", h.ChangePassword)
	}

	return r, &testEnv{svc: svc, repo: repo, refresh: refresh, reset: reset, mail: mail}
}
```

注册辅助函数返回双 token：

```go
type authTokens struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
}

func registerTokensForTest(...) authTokens
```

Handler 必测清单：

- 注册/登录返回双 token；
- 刷新成功、旧 refresh 401；
- 退出登录 200、退出后旧 refresh 401、重复退出 200；
- 请求重置 200、未知邮箱不发邮件；
- 重置成功、旧密码 401/新密码 200、重复 token 400；
- 列表过滤/排序/opaque 翻页；
- 普通用户改他人 403；
- admin 改他人 200、改他人密码 403；
- 无 token 401、Context 缺 userID 500；
- 认证失败响应是单个 JSON（证明 `c.Abort()` 生效）。

### 5.7 `repository_integration_test.go`

新增两类：

1. `TestUserRepositoryQueryIntegration`：
   - 过滤 email；
   - `sort=email&desc=true`；
   - keyset 第二页 id 全部大于第一页最后一条。
2. `TestTokenRepositoriesIntegration`：
   - refresh token 创建、查询、轮换、旧 token 失效；
   - `RevokeByHash` 按 token 退出登录且幂等；
   - `RevokeAllForUser`；
   - reset token 一次性消费。

无 `MYSQL_TEST_DSN` 时自动 `t.Skip`。

---

## 6. 解释关键代码

### 6.1 为什么越权测试要回查数据

只断言 403 不够：

```text
状态码 403
但数据已经被改了
```

所以越权测试要：

1. 断言 403 + `PERMISSION_DENIED`；
2. 重新 `FindByID`，确认昵称、密码没变。

### 6.2 为什么认证失败要断言 body 是单个 JSON

如果 `JWTAuth` 只 `return` 不 `Abort()`：

```text
401 body + Handler 追加的第二段 JSON
```

`json.Unmarshal` 会因为“多个顶层值”失败。
这个断言能结构性证明调用链真的中止了。

### 6.3 为什么集成测试要跳过

`go test ./...` 应该在没数据库的机器上也能通过：

```go
if dsn == "" {
    t.Skip("未设置 MYSQL_TEST_DSN，跳过集成测试")
}
```

---

## 7. 做一个小检查

```powershell
gofmt -l .
go vet ./...
go test ./...
```

期望全绿。

有 MySQL：

```powershell
$env:MYSQL_TEST_DSN = "root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27"
go test ./internal/user/ -run "TestUserRepository|TestTokenRepositories" -v
```

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| fake List 仍用 offset | 编译失败或测试语义不对 |
| 只断言状态码，不回查数据 | 越权写库可能被漏掉 |
| 不测旧 refresh token | 轮换可能没生效 |
| 不测重复 reset token | 一次性消费可能没生效 |
| 集成测试不 Skip | 无数据库机器上 `go test ./...` 失败 |
| Handler 测试只注册部分路由 | 请求命中 404，测不到真实逻辑 |

---

## 9. 下一篇

测试全绿后，下一篇 [13 运行验证](./13-run-and-verify.md)
会用 curl 把双 token、重置、分页、权限全流程跑一遍。
