# 13 · 运行验证 —— 从迁移到 curl 全流程

## 1. 这一阶段做什么

把所有改动串起来跑一遍：

- 迁移到版本 4；
- 启动服务；
- 用 curl 验证注册、登录、刷新、密码重置、分页、过滤、排序、权限。

这是“代码写完了”和“功能真的能用”之间的最后一步。

---

## 2. 为什么要做

单元测试覆盖逻辑，但真实 HTTP 还会暴露：

- 路由挂错组（比如 refresh 被 JWT 拦住）；
- JSON 字段名不对；
- 状态码不符合预期；
- 迁移没执行、表不存在；
- 日志里看不到 reset token。

所以必须做一次端到端冒烟。

### 依赖谁 / 谁依赖它

```text
migrations → MySQL
main.go → 启动 Server
router.go → 路由
Handler/Service/Repository → 业务
```

---

## 3. 手动执行什么命令

```powershell
docker compose up -d
make migrate-up
migrate -path migrations -database "mysql://root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27" version
make run
```

期望 `version` 是 `4`。

另开一个终端做下面的 curl。

---

## 4. 创建/修改什么文件

```text
无。本篇只做运行和验证。
```

---

## 5. 冒烟全流程

### 5.1 健康检查

```powershell
curl.exe http://localhost:9090/healthz
```

期望：

```json
{"status":"ok"}
```

### 5.2 注册并拿到双 token

```powershell
curl.exe -X POST http://localhost:9090/api/v1/auth/register `
  -H "Content-Type: application/json" `
  -d '{\"email\":\"level2@example.com\",\"password\":\"password123\",\"displayName\":\"Level2\"}'
```

期望：

```json
{
  "accessToken": "....",
  "refreshToken": "....",
  "user": {
    "name": "users/1",
    "email": "level2@example.com",
    "displayName": "Level2",
    "role": "user"
  }
}
```

记下 `accessToken` 和 `refreshToken`。

### 5.3 刷新并验证旧 token 失效

```powershell
curl.exe -X POST http://localhost:9090/api/v1/auth/refresh `
  -H "Content-Type: application/json" `
  -d '{\"refreshToken\":\"<上一步的 refreshToken>\"}'
```

期望：

- 200；
- 新的 `refreshToken` 与旧的不同。

再用**旧** refresh token 调一次：

```powershell
curl.exe -i -X POST http://localhost:9090/api/v1/auth/refresh `
  -H "Content-Type: application/json" `
  -d '{\"refreshToken\":\"<旧 refreshToken>\"}'
```

期望：

```text
HTTP/1.1 401 Unauthorized
{"error":{"code":"UNAUTHENTICATED","message":"invalid refresh token"}}
```

### 5.4 退出登录

用 5.3 拿到的新 `refreshToken`：

```powershell
curl.exe -X POST http://localhost:9090/api/v1/auth/logout `
  -H "Content-Type: application/json" `
  -d '{\"refreshToken\":\"<5.3 的新 refreshToken>\"}'
```

期望 200，响应体是 `{}`。

退出后再用同一个 refresh token 刷新：

```powershell
curl.exe -i -X POST http://localhost:9090/api/v1/auth/refresh `
  -H "Content-Type: application/json" `
  -d '{\"refreshToken\":\"<刚才用于退出的 refreshToken>\"}'
```

期望 401 `UNAUTHENTICATED`。

重复退出应当幂等成功：

```powershell
curl.exe -i -X POST http://localhost:9090/api/v1/auth/logout `
  -H "Content-Type: application/json" `
  -d '{\"refreshToken\":\"<刚才用于退出的 refreshToken>\"}'
```

期望仍然是 200。

### 5.5 密码重置

请求重置：

```powershell
curl.exe -X POST http://localhost:9090/api/v1/auth/request-password-reset `
  -H "Content-Type: application/json" `
  -d '{\"email\":\"level2@example.com\"}'
```

期望 200，响应体是 `{}`（Empty）。

到服务端日志里找：

```text
password reset mail (dev) to=level2@example.com token=xxxxx
```

复制 token，调用重置：

```powershell
curl.exe -X POST http://localhost:9090/api/v1/auth/reset-password `
  -H "Content-Type: application/json" `
  -d '{\"token\":\"<日志里的 token>\",\"newPassword\":\"new-password\"}'
```

期望 200。

验证旧密码失效：

```powershell
curl.exe -i -X POST http://localhost:9090/api/v1/auth/login `
  -H "Content-Type: application/json" `
  -d '{\"email\":\"level2@example.com\",\"password\":\"password123\"}'
```

期望 401。

验证新密码可用：

```powershell
curl.exe -X POST http://localhost:9090/api/v1/auth/login `
  -H "Content-Type: application/json" `
  -d '{\"email\":\"level2@example.com\",\"password\":\"new-password\"}'
```

期望 200，拿到新的双 token。

重复使用同一个 reset token：

```powershell
curl.exe -i -X POST http://localhost:9090/api/v1/auth/reset-password `
  -H "Content-Type: application/json" `
  -d '{\"token\":\"<刚才的 token>\",\"newPassword\":\"another-password\"}'
```

期望 400 `INVALID_ARGUMENT`。

### 5.6 列表分页、过滤、排序

用新登录拿到的 `accessToken`：

```powershell
curl.exe "http://localhost:9090/api/v1/users?pageSize=2" `
  -H "Authorization: Bearer <accessToken>"
```

期望：

- 返回 2 条；
- `nextPageToken` 不是 `"2"`，而是一串 base64。

把 `nextPageToken` 原样放进下一页：

```powershell
curl.exe "http://localhost:9090/api/v1/users?pageSize=2&pageToken=<nextPageToken>" `
  -H "Authorization: Bearer <accessToken>"
```

过滤：

```powershell
curl.exe "http://localhost:9090/api/v1/users?email=level2%40example.com" `
  -H "Authorization: Bearer <accessToken>"
```

两个过滤参数同时传时按 AND 组合：

```powershell
curl.exe "http://localhost:9090/api/v1/users?email=level2%40example.com&displayName=Level2" `
  -H "Authorization: Bearer <accessToken>"
```

排序（`sort` + `desc`）：

```powershell
curl.exe "http://localhost:9090/api/v1/users?sort=email&desc=true" `
  -H "Authorization: Bearer <accessToken>"
```

非法字段：

```powershell
curl.exe -i "http://localhost:9090/api/v1/users?sort=password" `
  -H "Authorization: Bearer <accessToken>"
```

期望 400 `INVALID_ARGUMENT`。

接口文档由 `buf generate` 产出，可执行 `Get-ChildItem gen/openapi` 确认 `openapi.yaml` 存在，并检查里面是 `pageSize` / `pageToken` / `email` / `displayName` / `sort` / `desc`（与上面的 curl 一致）。

### 5.7 权限：普通用户 403

再注册一个用户：

```powershell
curl.exe -X POST http://localhost:9090/api/v1/auth/register `
  -H "Content-Type: application/json" `
  -d '{\"email\":\"other@example.com\",\"password\":\"password123\",\"displayName\":\"Other\"}'
```

假设它的 `name` 是 `users/2`。
用 `users/1` 的 accessToken 改 `users/2`：

```powershell
curl.exe -i -X PATCH http://localhost:9090/api/v1/users/2 `
  -H "Authorization: Bearer <users/1 的 accessToken>" `
  -H "Content-Type: application/json" `
  -d '{\"displayName\":\"Hacked\"}'
```

期望 403：

```json
{"error":{"code":"PERMISSION_DENIED","message":"permission denied"}}
```

### 5.8 提升管理员

在 MySQL 里执行：

```sql
UPDATE users SET role = 'admin' WHERE id = 1;
```

不需要重新登录，直接用原来的 accessToken 再改一次：

```powershell
curl.exe -X PATCH http://localhost:9090/api/v1/users/2 `
  -H "Authorization: Bearer <users/1 的 accessToken>" `
  -H "Content-Type: application/json" `
  -d '{\"displayName\":\"ByAdmin\"}'
```

期望 200，`displayName` 变成 `ByAdmin`。

管理员改他人密码仍然不行：

```powershell
curl.exe -i -X POST http://localhost:9090/api/v1/users/2/password `
  -H "Authorization: Bearer <users/1 的 accessToken>" `
  -H "Content-Type: application/json" `
  -d '{\"currentPassword\":\"password123\",\"newPassword\":\"newpassword456\"}'
```

期望 403。

---

## 6. 解释关键观察点

### 6.1 为什么提升 admin 后旧 token 立即生效

角色没有写在 JWT 里。Service 每次写操作都查数据库：

```go
actor, err := s.repo.FindByID(ctx, actorID)
if actor.Role != RoleAdmin { ... }
```

所以 `UPDATE users SET role='admin'` 后，旧 token 立即获得管理员权限。

### 6.2 为什么管理员改密码仍 403

`ChangePassword` 只允许：

```go
if actorID != targetID {
    return ErrPermissionDenied
}
```

管理员没有例外。

### 6.3 为什么 reset token 只能用一次

`Consume` 的条件 UPDATE：

```sql
UPDATE password_reset_tokens
SET used_at = NOW()
WHERE token_hash = ? AND used_at IS NULL AND expires_at > NOW();
```

第二次 `RowsAffected = 0`，返回 400。

---

## 7. 做一个小检查

全部跑完后：

```powershell
gofmt -l .
go build ./...
go vet ./...
go test ./...
buf lint
```

期望全绿，且 `gofmt -l .` 无输出。

数据库版本：

```powershell
migrate -path migrations -database "mysql://root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27" version
```

期望 `4`。

---

## 8. 常见错误速查

| 现象 | 可能原因 |
| ---- | -------- |
| 启动报 `Unknown column 'role'` | 迁移没执行 |
| `/auth/refresh` 返回 401 `missing bearer token` | 路由挂到了 `protected` |
| `/auth/logout` 返回 404 | 路由没注册 |
| 退出后 refresh 仍成功 | `RevokeByHash` 没更新 `revoked_at` |
| 重置接口 404 | 路由没注册 |
| 日志里没有 reset token mail | `MailSender` 没注入或邮箱不存在 |
| `nextPageToken` 是 `"2"` | 还在用旧 offset 分页 |
| 普通用户改他人返回 500 | `ErrPermissionDenied` 没映射 403 |
| 管理员提权后仍 403 | Service 没查 `actor.Role` |
| 管理员改他人密码 200 | `ChangePassword` 漏了 actorID/targetID 检查 |

---

## 9. 下一篇

功能已经验证。下一篇 [14 复盘](./14-review.md)
会把分层图、关键取舍和完成清单收束起来。
