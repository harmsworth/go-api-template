# 00 · Level 2 总览 —— 从 V1.0 到认证与查询补全

## 1. 这一阶段做什么

把 V1.0 基础模板升级到 Level 2，补齐六件事：

1. 资源属主校验：只能改/删自己的账号；
2. Refresh Token：短期 Access Token + 可轮换的 Refresh Token；
3. Password Reset：忘记密码后通过一次性令牌重置；
4. Opaque 分页：`page_token` 改成 base64 编码的 keyset cursor；
5. Filtering / Ordering：列表支持过滤和排序；
6. 角色与管理员权限：管理员可以改/删其他用户，但仍不能替别人改密码。

本系列共 15 篇，按代码依赖顺序组织：

```text
模型/迁移
  ↓
领域错误/存储
  ↓
配置/平台
  ↓
HTTP 契约（proto）
  ↓
服务层（装配 → 凭据 → 重置 → 查询 → 授权）
  ↓
Handler
  ↓
路由/组装
  ↓
测试
  ↓
运行验证
```

> 本系列教的是**最终代码**，不按历史提交顺序讲解。
> 入口是本文件，后续章节按代码依赖顺序编排。

***

## 2. 为什么要做

### 2.1 为什么不按功能写

按功能组织的话，章节顺序会是这样：

```text
01 属主授权（Handler）
02 Refresh（proto → migration → model → repo → service → handler）
03 Reset（又回到 proto → migration → model → repo → service → handler）
04 分页（又回到 service/repository）
05 过滤排序（又回到 service/repository/proto/handler）
06 角色（又回到 model/migration/service/handler）
```

对一个要手写代码的新手来说，这有几个问题：

- 同一个文件被反复改：`service.go` 改 5 次，`handler.go` 改 6 次；
- 读完 01 只看到 Handler，不知道 Model 和 Repository 最终长什么样；
- 每篇都从 proto/migration 重新开始，读者很难建立“分层代码”的整体印象。

本系列改成“先底层、后上层”：

```text
先写模型和表 → 再写存储 → 再写服务 → 最后写 HTTP
```

这样每一层只在前一层完成后才开始，改文件次数更少，依赖关系更清楚。

### 2.2 一个重要的编译边界

本项目有一个约定：**接口由消费者定义**。

- `Service` 接口定义在 `internal/user/handler.go`；
- `Repository` / `RefreshTokenRepository` / `PasswordResetRepository` 接口定义在 `internal/user/service.go`。

因此，改 Service 方法签名时，Handler 的接口和调用点必须同步改，否则 `go build ./...` 会失败。

本系列的处理方式是：

> **层为主 + 边界最小同步**：服务层章节可以改 Handler 的接口和调用点，但完整的 HTTP 端点逻辑集中到 Handler 章节。

这样每一章结束时项目都尽量保持可编译，同时不把 Handler 的细节提前塞进服务层。

***

## 3. 手动执行什么命令

在项目根目录执行：

```powershell
go version                 # go1.26.x
buf --version              # 1.73.0
docker --version           # 任意较新版本
go test ./...              # 开始前应当全绿
```

数据库与迁移：

```powershell
docker compose up -d
make migrate-up
migrate -path migrations -database "mysql://root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27" version
```

版本说明：

- **从 V1.0 开始手写**：`migrations/` 里只有 `000001`，此时 `version` 是 `1`；
- 每写一篇迁移后再执行一次 `make migrate-up`，版本依次到 `2`、`3`、`4`；
- **如果当前仓库已经是最终代码**：`migrations/` 已经有 `000001`\~`000004`，直接 `up` 会到 `4`，这是正常的。

> 建议在单独分支或复制的目录里手写，避免把当前可用代码改坏。

***

## 4. 创建/修改什么文件

最终代码结构：

```text
internal/
├── platform/
│   └── mail/
│       └── mail.go                 # 新增：开发环境 LogSender
└── user/
    ├── refresh_token.go            # 新增：RefreshToken 模型 + Repository
    ├── password_reset.go           # 新增：PasswordResetToken 模型 + Repository
    ├── model.go                    # 修改：User.Role
    ├── errors.go                   # 修改：新增领域错误
    ├── repository.go               # 修改：List 改为 ListQuery
    ├── service.go                  # 修改：双 token、重置、查询、授权
    ├── handler.go                  # 修改：新端点、过滤排序、403
    ├── middleware.go               # 检查：认证失败必须 c.Abort()
    ├── service_test.go             # 修改：新增 fake 与测试
    ├── handler_test.go             # 修改：新测试环境与端点测试
    └── repository_integration_test.go
migrations/
├── 000002_add_refresh_tokens.up/down.sql
├── 000003_add_password_reset_tokens.up/down.sql
└── 000004_add_user_role.up/down.sql
proto/user/v1/user.proto            # 修改：role、双 token、重置、email/display_name/sort/desc、google.api.http 注解
gen/go/user/v1/user.pb.go           # buf generate
gen/openapi/openapi.yaml            # buf generate（OpenAPI 3 文档）
internal/app/router.go              # 修改：3 条公开路由
cmd/server/main.go                  # 修改：新 Repository/MailSender
internal/platform/config/config.go  # 修改：RefreshTTLHours
configs/config.yaml                 # 修改：Access 1h / Refresh 7d
```

***

## 5. 把什么代码写进去

本阶段没有代码，先记住最终 API：

| 方法     | 路径                                    | 认证 | 说明                                           |
| ------ | ------------------------------------- | -- | -------------------------------------------- |
| POST   | `/api/v1/auth/register`               | 否  | 注册并返回双 token                                 |
| POST   | `/api/v1/auth/login`                  | 否  | 登录并返回双 token                                 |
| POST   | `/api/v1/auth/refresh`                | 否  | 用 refresh token 换新 token                     |
| POST   | `/api/v1/auth/logout`                 | 否  | 用 refresh token 退出登录，幂等                      |
| POST   | `/api/v1/auth/request-password-reset` | 否  | 发送重置邮件；邮箱不存在也返回 200                          |
| POST   | `/api/v1/auth/reset-password`         | 否  | 用一次性 token 设置新密码                             |
| GET    | `/api/v1/users`                       | 是  | 支持 `pageSize`、`pageToken`、`email`、`displayName`、`sort`、`desc` |
| GET    | `/api/v1/users/:id`                   | 是  | 登录即可读                                        |
| PATCH  | `/api/v1/users/:id`                   | 是  | 本人或管理员                                       |
| DELETE | `/api/v1/users/:id`                   | 是  | 本人或管理员                                       |
| POST   | `/api/v1/users/:id/password`          | 是  | 仅本人 + currentPassword                        |

***

## 6. 解释关键代码

### 6.1 分层图

```text
HTTP 请求
  ↓
Router（internal/app/router.go）
  ↓
JWTAuth（internal/user/middleware.go）
  ↓
Handler（internal/user/handler.go）
  ↓ 绑定 proto → protovalidate → 调 Service → 映射错误
Service（internal/user/service.go）
  ↓ 业务规则 + 接口定义
Repository（repository.go / refresh_token.go / password_reset.go）
  ↓ GORM / MySQL
MySQL
```

### 6.2 阅读顺序

| 章节 | 主题         | 主要文件                                                         |
| -- | ---------- | ------------------------------------------------------------ |
| 00 | 总览（本篇）     | —                                                            |
| 01 | 模型与迁移      | model.go、refresh\_token.go、password\_reset.go、migrations     |
| 02 | 领域错误与存储    | errors.go、service.go 接口、refresh\_token.go、password\_reset.go |
| 03 | 配置与平台      | config.go、config.yaml、mail.go                                |
| 04 | HTTP 契约    | user.proto、gen/go、gen/openapi                                |
| 05 | 服务层装配      | service.go 结构、NewService、main.go                             |
| 06 | 服务层：凭据     | TokenPair、Register/Login/Refresh、ChangePassword              |
| 07 | 服务层：密码重置   | RequestPasswordReset、ResetPassword                           |
| 08 | 查询层        | ListQuery、ListUsers、List、过滤排序                                |
| 09 | 服务层：授权     | authorizeTarget、Update/Delete、middleware Abort               |
| 10 | Handler 端点 | Service 接口、新端点、mapError                                      |
| 11 | 路由与组装      | router.go、main.go 复核                                         |
| 12 | 测试         | service\_test、handler\_test、集成测试                             |
| 13 | 运行验证       | migrate、run、curl                                             |
| 14 | 复盘         | 分层图、取舍、清单                                                    |

### 6.3 每篇的固定结构

和 `docs/level1` 一样，每篇都按这 7 段写：

1. 这一阶段做什么
2. 为什么要做
3. 手动执行什么命令
4. 创建/修改什么文件
5. 把什么代码写进去
6. 解释关键代码
7. 做一个小检查

必要时追加“常见错误速查”。

***

## 7. 做一个小检查

开始前确认：

```powershell
go test ./...
```

应当全绿。

如果你是从 V1.0 开始手写：

```powershell
migrate -path migrations -database "mysql://root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27" version
```

应当输出 `1`（或 `no migration`，如果库是空的）。

如果你接手的是最终仓库，输出 `4` 也是正常的。

> **本阶段成果：** 你知道 Level 2 最终长什么样、按什么顺序写、每层负责什么，以及为什么 Service 签名变化要同步 Handler。

***

## 8. 下一篇

下一篇 [01 模型与迁移](./01-model-and-migrations.md)：先给 `users` 加 `role`，再建 refresh token 和 password reset token 两张表。
