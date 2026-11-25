# 04 · HTTP 契约 —— 一次改完 proto

## 1. 这一阶段做什么

把 Level 2 所有 API 变化一次性写进 `proto/user/v1/user.proto`，然后生成 Go 代码。

包括：

- `User.role`
- `TokenResponse.refresh_token`
- `RefreshTokenRequest` + `Refresh` RPC
- `RequestPasswordResetRequest` / `ResetPasswordRequest` + 两个 RPC
- `ListUsersRequest` 的过滤与排序参数（`email` / `display_name` / `sort` / `desc`）

---

## 2. 为什么要做

### 2.1 proto 是 API 的唯一真相

本项目是 proto-first：

```text
proto 定义“有什么字段、什么接口、什么校验规则”
  ↓ buf generate
gen/go/user/v1/user.pb.go
  ↓
Handler 用生成的请求/响应类型
```

如果先写 Handler，再补 proto，很容易出现：

- Handler 用了 `req.RefreshToken`，但 proto 没有这个字段；
- 客户端看到的字段和代码不一致；
- 校验规则散落在 Handler 里。

### 2.2 为什么放在服务层之前

Service 本身不依赖 proto（它只处理 Go 结构体和领域错误）。
但后面服务层章节需要和 Handler 做“边界同步”：

- Register/Login 要返回 `TokenResponse` 的 refresh token；
- ListUsers 要用 `ListUsersRequest` 的 `email` / `display_name` / `sort` / `desc`。

所以先把 proto 生成好，后面 Handler 同步时就有类型可用。

### 2.3 依赖谁 / 谁依赖它

```text
proto/user/v1/user.proto
    ↓ buf generate
gen/go/user/v1/user.pb.go
    ↓
internal/user/handler.go（第 10 篇使用）
```

---

## 3. 手动执行什么命令

```powershell
buf lint
buf generate
```

生成完成后检查：

```powershell
Select-String -Path gen\go\user\v1\user.pb.go -Pattern 'Role|RefreshToken|Email|DisplayName|Sort|Desc'
Select-String -Path gen\openapi\openapi.yaml -Pattern '^    /'
```

`buf generate` 同时产出两类文件：Go 代码进 `gen/go/`，OpenAPI 3 文档进 `gen/openapi/openapi.yaml`。

---

## 4. 创建/修改什么文件

```text
修改：proto/user/v1/user.proto
生成：gen/go/user/v1/user.pb.go
生成：gen/openapi/openapi.yaml
```

---

## 5. 把什么代码写进去

### 5.1 `User` 增加 role

```proto
message User {
  string name = 1;  // 例如: users/1
  string email = 2;
  string display_name = 3;
  google.protobuf.Timestamp create_time = 4;
  google.protobuf.Timestamp update_time = 5;
  // role 是用户的角色，当前只有 "user" 和 "admin"。
  // 它只能在服务端赋值，创建/更新接口都不接受客户端传入。
  string role = 6;
}
```

**不要**把 `role` 加到 `CreateUserRequest` / `RegisterRequest` / `UpdateUserRequest`，
否则客户端可以自己注册成 admin。

### 5.2 `ListUsersRequest` 增加过滤与排序参数

```proto
message ListUsersRequest {
  int32 page_size = 1 [(buf.validate.field).int32 = {gte: 0, lte: 100}];
  // page_token 是不透明令牌，客户端只能原样回传，不能解析或构造。
  string page_token = 2;

  // 旧版本使用 filter / order_by 字符串 DSL，现已改为独立参数，字段号保留不复用。
  reserved 3, 4;
  reserved "filter", "order_by";

  // email 精确匹配。不传（或传空）表示该条件不参与过滤。
  optional string email = 5 [(buf.validate.field).string.email = true];

  // display_name 精确匹配。不传（或传空）表示该条件不参与过滤。
  optional string display_name = 6 [(buf.validate.field).string.min_len = 1];

  // sort 指定排序字段，取值为以下之一：
  //   id | name | email | display_name | create_time | update_time
  // 其中 name 等价于 id（资源名 users/{id} 按 id 排序）。
  // 不传时默认 id；传入白名单之外的值返回 400 INVALID_ARGUMENT。
  string sort = 7;

  // desc 指定排序方向：
  //   true  = 降序（DESC）
  //   false = 升序（ASC），默认值；不传等价于 false
  bool desc = 8;
}
```

### 5.3 service 块补 `google.api.http` 注解

文件顶部补 `import "google/api/annotations.proto";`，并把每个 RPC 从单行 `;` 改成块形式：

```proto
import "google/api/annotations.proto";

service UserService {
  // CreateUser 在 users 集合中创建用户（公开接口）。
  rpc CreateUser(CreateUserRequest) returns (User) {
    option (google.api.http) = { post: "/api/v1/users" body: "*" };
  }
  // GetUser 按资源名 users/{id} 读取用户（需要登录）。
  rpc GetUser(GetUserRequest) returns (User) {
    option (google.api.http) = { get: "/api/v1/{name=users/*}" };
  }
  // ChangePassword 修改本人密码，需要提供 currentPassword；仅本人可操作。
  rpc ChangePassword(ChangePasswordRequest) returns (google.protobuf.Empty) {
    option (google.api.http) = { post: "/api/v1/{name=users/*}/password" body: "*" };
  }
  // 其余 9 个 RPC 同理，完整清单见 proto 文件
}
```

要点：

- 注解是 `gen/openapi/openapi.yaml` 的唯一输入。没有注解时文档的 `paths` 是空对象；
- 注解不改变运行时，路由仍在 `internal/app/router.go`，两边必须逐条对齐；
- `buf.yaml` 的 `deps` 要加 `buf.build/googleapis/googleapis`，否则 `google/api/annotations.proto` 找不到；
- `{name=users/*}` 生成 `/api/v1/users/{user}`，对应 Gin 的 `/api/v1/users/:id`。

### 5.4 新增 refresh / reset 请求

```proto
// RefreshTokenRequest 用 refresh token 换取新的 access token。
// 轮换成功后旧 refresh token 立即失效，响应里会返回新的 refresh token。
message RefreshTokenRequest {
  string refresh_token = 1 [(buf.validate.field).string.min_len = 1];
}

// LogoutRequest 退出登录：吊销客户端当前持有的 refresh token。
// 重复调用也返回成功，方便客户端在网络异常后重试。
message LogoutRequest {
  string refresh_token = 1 [(buf.validate.field).string.min_len = 1];
}

// RequestPasswordResetRequest 请求发送重置密码邮件。
// 无论邮箱是否存在，服务端都返回成功，避免泄露邮箱注册状态。
message RequestPasswordResetRequest {
  string email = 1 [(buf.validate.field).string.email = true];
}

// ResetPasswordRequest 用邮件里的 token 设置新密码。
message ResetPasswordRequest {
  string token = 1 [(buf.validate.field).string.min_len = 1];
  string new_password = 2 [(buf.validate.field).string = {min_len: 8, max_len: 72}];
}
```

### 5.4 `TokenResponse` 增加 refresh_token

```proto
message TokenResponse {
  string access_token = 1;
  User user = 2;
  string refresh_token = 3;
}
```

### 5.5 service 增加 RPC

```proto
service UserService {
  rpc CreateUser(CreateUserRequest) returns (User);
  rpc GetUser(GetUserRequest) returns (User);
  rpc ListUsers(ListUsersRequest) returns (ListUsersResponse);
  rpc UpdateUser(UpdateUserRequest) returns (User);
  rpc DeleteUser(DeleteUserRequest) returns (google.protobuf.Empty);
  rpc Register(RegisterRequest) returns (TokenResponse);
  rpc Login(LoginRequest) returns (TokenResponse);
  rpc Refresh(RefreshTokenRequest) returns (TokenResponse);
  rpc Logout(LogoutRequest) returns (google.protobuf.Empty);
  rpc ChangePassword(ChangePasswordRequest) returns (google.protobuf.Empty);
  rpc RequestPasswordReset(RequestPasswordResetRequest) returns (google.protobuf.Empty);
  rpc ResetPassword(ResetPasswordRequest) returns (google.protobuf.Empty);
}
```

---

## 6. 解释关键代码

### 6.1 为什么 `role` 只放在输出资源里

`role` 是服务端事实，不是客户端输入：

```text
客户端只能注册/更新自己的 email、display_name、password
role 只能由服务端设置（默认 user，管理员由运维提升）
```

如果把 `role` 放进 `RegisterRequest`，任何人都能注册成 admin。

### 6.2 为什么 `refresh_token` 放在 TokenResponse

注册、登录、刷新都返回同一类结果：

```text
access_token  → 访问业务接口
refresh_token → 换下一对 token
user          → 客户端展示当前用户
```

用一个 `TokenResponse` 复用，避免定义三个结构一样的响应。

### 6.3 为什么过滤和排序不用字符串 DSL

早期版本用过：

```text
filter=email = "a@example.com"
orderBy=create_time desc
```

这种 DSL 的问题不是解析麻烦，而是**契约不可机读**：OpenAPI 只能生成两个 `type: string`，
前端无法从中知道哪些字段可过滤、可排序，必须再问后端要一份字段清单。

现在改成独立参数：

```text
email=alice@example.com
displayName=Alice
sort=create_time
desc=true
```

- `email` / `display_name` 用 `optional` 声明：不传时 protovalidate 跳过校验；传了才校验格式。
  如果省掉 `optional`，proto3 的零值也会被校验，`email` 规则会把"没传"判成非法。
- `sort` 仍是字符串，但取值由 Service 的白名单校验（白名单之外的返回 400），
  值里的字段名继续使用 proto 字段名（`create_time`、`display_name`）。
- OpenAPI 中每个参数都有独立类型与说明，前端可以直接生成表单和排序控件。

旧字段号 3、4 用 `reserved` 保留，避免以后误复用；新字段从 5 开始。

### 6.4 生成后的字段名

proto 字段是 snake_case，protojson 输出是 camelCase：

| proto | JSON |
| ----- | ---- |
| `refresh_token` | `refreshToken` |
| `display_name` | `displayName` |
| `page_token` | `pageToken` |

Handler 用 protojson，所以客户端看到的是 camelCase。

查询参数同样是 camelCase：`ListUsersRequest` 的 `page_size` / `page_token` / `display_name` / `desc`
对应 URL 上的 `pageSize` / `pageToken` / `displayName` / `desc`；`email`、`sort` 名字不变。
只有 `sort` 的**值**仍使用 proto 字段名（`create_time`、`display_name`）。

---

### 6.5 为什么 Logout 也接收 refresh_token

退出登录要吊销的是**当前设备的 refresh token**，而不是 access token。

- access token 是无状态 JWT，服务端不能直接吊销；
- refresh token 存在数据库里，可以按哈希吊销；
- 退出只影响当前设备，不需要“退出所有设备”。

如果以后需要“退出所有设备”，应该提供另一个端点，在受保护路由里调用 `RevokeAllForUser`。

---

## 7. 做一个小检查

```powershell
buf lint
buf generate
go build ./...
```

期望：

- `buf lint` 无输出；
- `go build ./...` 通过；
- `gen/go/user/v1/user.pb.go` 里有：

```text
Role
RefreshTokenRequest
LogoutRequest
TokenResponse.RefreshToken
ListUsersRequest.Email
ListUsersRequest.DisplayName
ListUsersRequest.Sort
ListUsersRequest.Desc
```

如果 `go build` 报 `userv1.User has no field Role`，说明 `buf generate` 没执行。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 只改 proto，不执行 `buf generate` | Handler 编译失败 |
| 把 `role` 加进 Register/Update 请求 | 客户端可以提权 |
| `refresh_token` 字段编号和已有字段冲突 | 生成代码字段错乱 |
| 在 proto 里写复杂 filter 校验 | protovalidate 难以表达，应该放 Service |
| 忘记 `buf lint` | 可能违反团队 proto 规范 |

---

## 9. 下一篇

契约已经生成。下一篇 [05 服务层装配](./05-service-wiring.md)
会先把 Service 的依赖接好，再逐个添加业务方法。
