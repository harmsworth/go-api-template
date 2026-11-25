# 09 · 服务层：授权 —— 本人或管理员

## 1. 这一阶段做什么

把“只能操作自己”升级为“本人或管理员可以操作”：

- Service 新增 `authorizeTarget`；
- `UpdateUser` / `DeleteUser` 改成 actorID + targetID；
- Handler 用 `actorAndTarget` 取两个 id；
- 越权返回 403；
- 检查 `JWTAuth` 认证失败是否调用了 `c.Abort()`。

`ChangePassword` 已经在 06 篇改成最终签名，本篇不再重复。

---

## 2. 为什么要做

### 2.1 旧规则只有“本人”

V1.0 / 01 的规则：

```text
JWT userID == URL users/{id} ?
  是 → 允许
  否 → 403
```

它无法表达“管理员可以改别人”。

### 2.2 新规则

```text
加载目标用户
  ↓
actorID == targetID ?
  是 → 允许
  ↓
加载 actor
  ↓
actor.Role == "admin" ?
  是 → 允许
  否 → ErrPermissionDenied
```

### 2.3 管理员不能改别人密码

改密码需要：

1. 本人；
2. 正确的 `currentPassword`。

管理员不知道别人的当前密码，也不应该知道。
所以 `ChangePassword` 仍然只允许 `actorID == targetID`。

### 2.4 依赖谁 / 谁依赖它

```text
User.Role（第 01 篇）
ErrPermissionDenied（第 02 篇）
        ↓
Service.authorizeTarget
        ↓
UpdateUser / DeleteUser
        ↓
Handler actorAndTarget / mapError 403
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
修改：internal/user/handler.go
修改：internal/user/middleware.go（只检查/修复 Abort）
```

---

## 5. 把什么代码写进去

### 5.1 `service.go`：新增 authorizeTarget

```go
// authorizeTarget 加载目标用户，并判断 actor 是否有权操作它。
// 权限规则：本人，或 actor 的角色是 admin。
func (s *service) authorizeTarget(ctx context.Context, actorID, targetID int64) (*User, error) {
	target, err := s.repo.FindByID(ctx, targetID)
	if err != nil {
		return nil, err
	}
	if actorID == targetID {
		return target, nil
	}

	actor, err := s.repo.FindByID(ctx, actorID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, ErrPermissionDenied
		}
		return nil, err
	}
	if actor.Role != RoleAdmin {
		return nil, ErrPermissionDenied
	}
	return target, nil
}
```

### 5.2 `service.go`：修改 UpdateUser

```go
// UpdateUser 修改昵称。管理员可以修改任意用户，普通用户只能修改自己。
func (s *service) UpdateUser(ctx context.Context, actorID, targetID int64, displayName string) (*User, error) {
	u, err := s.authorizeTarget(ctx, actorID, targetID)
	if err != nil {
		return nil, err
	}
	u.DisplayName = displayName
	if err := s.repo.Update(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}
```

### 5.3 `service.go`：修改 DeleteUser

```go
// DeleteUser 删除用户。管理员可以删除任意用户，普通用户只能删除自己。
func (s *service) DeleteUser(ctx context.Context, actorID, targetID int64) error {
	if _, err := s.authorizeTarget(ctx, actorID, targetID); err != nil {
		return err
	}
	return s.repo.Delete(ctx, targetID)
}
```

### 5.4 Handler Service 接口同步

```go
	UpdateUser(ctx context.Context, actorID, targetID int64, displayName string) (*User, error)
	DeleteUser(ctx context.Context, actorID, targetID int64) error
```

`ChangePassword` 已经是 actorID/targetID，不用再改。

### 5.5 Handler UpdateUser

```go
	actorID, targetID, ok := actorAndTarget(c)
	if !ok {
		return
	}
	u, err := h.service.UpdateUser(c.Request.Context(), actorID, targetID, req.DisplayName)
	if err != nil {
		h.mapError(c, err)
		return
	}
	writeProto(c, http.StatusOK, userToProto(u))
```

### 5.6 Handler DeleteUser

```go
	actorID, targetID, ok := actorAndTarget(c)
	if !ok {
		return
	}
	if err := h.service.DeleteUser(c.Request.Context(), actorID, targetID); err != nil {
		h.mapError(c, err)
		return
	}
	writeProto(c, http.StatusOK, &emptypb.Empty{})
```

### 5.7 Handler userToProto 带 role

```go
func userToProto(u *User) *userv1.User {
	return &userv1.User{
		Name:        resourceType + "/" + strconv.FormatInt(u.ID, 10),
		Email:       u.Email,
		DisplayName: u.DisplayName,
		Role:        u.Role,
		CreateTime:  timestamppb.New(u.CreatedAt),
		UpdateTime:  timestamppb.New(u.UpdatedAt),
	}
}
```

### 5.8 `middleware.go`：认证失败必须 Abort

确认两个失败分支都是：

```go
if !ok || token == "" {
	writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "missing bearer token")
	c.Abort()
	return
}

userID, err := m.Parse(token)
if err != nil {
	writeError(c, http.StatusUnauthorized, "UNAUTHENTICATED", "invalid token")
	c.Abort()
	return
}
```

如果只有 `return` 没有 `c.Abort()`，Gin 会继续执行后面的 Handler。

---

## 6. 解释关键代码

### 6.1 为什么权限判断放 Service

Handler 只有：

- JWT 里的 `actorID`；
- URL 里的 `targetID`。

它不知道 actor 的 role。要查 role 就要访问数据库，这属于业务/存储访问，
所以放到 Service。

### 6.2 为什么先查目标

```go
target, err := s.repo.FindByID(ctx, targetID)
if err != nil {
	return nil, err
}
```

目标不存在返回 404，而不是 403。
这样“资源不存在”和“没权限”不会混在一起。

### 6.3 本人不查 actor

```go
if actorID == targetID {
	return target, nil
}
```

本人操作只需要一次查询，不用再查 actor 的 role。

### 6.4 actor 不存在返回 403

如果 JWT 还有效但用户已被删除：

```go
actor, err := s.repo.FindByID(ctx, actorID)
if errors.Is(err, ErrUserNotFound) {
	return nil, ErrPermissionDenied
}
```

返回 403，不告诉调用方“actor 不存在”。

### 6.5 401 / 403 / 500

| 情况 | 状态码 | 原因 |
| ---- | ------ | ---- |
| 没有 token / token 无效 | 401 | 客户端重新登录可解决 |
| 已登录但操作别人 | 403 | 换一个请求可解决 |
| Context 里没有 userID | 500 | 路由/中间件装配错误，客户端无解 |

### 6.6 为什么必须 `c.Abort()`

Gin 的 `c.Next()` 会遍历整条 Handler 链。
中间件只 `return` 不会阻止后面的 Handler：

```text
JWTAuth 写 401 → return
  ↓
Gin 继续执行 UpdateUser
  ↓
可能写库 + 追加第二段 JSON
```

`c.Abort()` 才会把索引推到终止位置，停止后续 Handler。

---

## 7. 做一个小检查

```powershell
gofmt -l .
go build ./...
```

期望：

- `gofmt -l .` 为空；
- `go build ./...` 通过；
- `service.go` 里有 `authorizeTarget`；
- `handler.go` 的 Service 接口里 Update/Delete 是 actorID/targetID；
- `middleware.go` 两个失败分支都有 `c.Abort()`。

如果报 `not enough arguments`，检查 Handler 调用点是否还传旧参数。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 把 role 判断放在 Handler | Handler 拿不到 role，只能再查库，破坏分层 |
| 把 role 加进注册/更新请求 | 客户端可以自己提权 |
| 管理员改他人密码跳过 currentPassword | 管理员获得账号接管能力 |
| 目标不存在返回 403 | 应返回 404，避免伪装“没权限” |
| Context 缺 userID 返回 403 | 服务端装配错误被伪装成权限问题 |
| 只 `return` 不 `c.Abort()` | 401 后 Handler 继续执行，可能写库 |
| 忘记给 `userToProto` 加 role | 客户端看不到角色 |

---

## 9. 下一篇

授权已经完成。下一篇 [10 Handler 端点](./10-handler-endpoints.md)
会把 Refresh、Password Reset 三个端点补上，并统一错误映射。
