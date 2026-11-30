# 架构说明

本文回答四个问题：请求是怎么流动的？platform 能力怎么被使用？为什么这么组织代码？
以及几个关键取舍（没有 Wire、没有 AutoMigrate、Package by Feature）。

## 1. 一个请求的完整旅程

```text
HTTP 请求
   ↓
Gin Router（internal/app/router.go，手动注册路由）
   ↓
JWT Middleware（internal/user/middleware.go，受保护路由才会经过）
   ↓ 解析 Bearer Token → 得到 userID 写入 Gin Context
Handler（internal/user/handler.go）
   ↓ 参数解析：JSON → proto message（protojson）
   ↓ 校验：protovalidate（规则声明在 proto/user/v1/user.proto）
   ↓ 调用 Service，把领域错误映射成 HTTP 状态码
Service（internal/user/service.go）
   ↓ 业务规则：注册/登录/刷新凭据/改密/密码重置/分页过滤排序/密码哈希（bcrypt）
   ↓ 依赖 Repository、RefreshTokenRepository、PasswordResetRepository、TokenIssuer、MailSender 接口
Repository（internal/user/repository.go）
   ↓ 数据库读写，把 GORM/MySQL 错误翻译成领域错误
GORM（internal/platform/database/mysql.go 提供连接）
   ↓
MySQL
```

依赖方向是单向的：`Handler → Service → Repository`。
上层只依赖下层的**接口**（Repository、RefreshTokenRepository、PasswordResetRepository、TokenIssuer、MailSender），下层不知道上层的存在。

## 2. Platform 能力

```text
internal/platform/
├── config/    读 YAML 配置，只有 main.go 使用
├── database/  创建 *gorm.DB，只有 main.go 使用
├── jwt/       签发/解析 access token，被 Service（经 TokenIssuer 接口）和 Middleware 使用
└── mail/      发送邮件的最小接口实现；当前 LogSender 开发环境写日志，生产替换实现
```

规则：业务 Feature（internal/user）不直接读配置、不自己连数据库，
platform 能力全部由 main.go 构造后作为参数传入。

## 3. 为什么 Package by Feature

第一版只有一个 Feature，所以业务代码都在 `internal/user/`：
model / repository / service / handler / middleware / errors 都在一起。

好处：新增一个 Feature（比如 `internal/todo/`）就是复制一个目录再改；
看代码时，一个 Feature 的所有逻辑在一个包内，不用跨 5 个全局目录跳转。
如果按技术层分包（controllers/ services/ repositories/ models/），
加一个功能要同时改 5 个目录——第一版没有这个必要。

## 4. 为什么没有 Wire

依赖只有一条链：`db → repo → service → handler → router → server`，
在 main.go 里 10 行就能写完，且每个构造函数都是普通 Go 函数。
Wire 解决的是"依赖图复杂到人工维护容易出错"的问题——本项目还没有这个问题。
等依赖多了、组装代码开始变难读时，再考虑引入（docs/next-step.md Level 5）。

## 5. 为什么用 golang-migrate 而不是 GORM AutoMigrate

- AutoMigrate 只会"加字段/加表"，删列、改类型、改索引都很不可靠；
- 迁移是需要评审和回滚的变更，应该是**显式的 SQL 文件**（migrations/），
  进版本库、走 `make migrate-up` 执行，而不是程序启动时的隐式行为；
- 启动即迁移在多实例部署时是竞态源头。

所以本项目：启动 = 连接数据库 + 起 HTTP，仅此而已。

## 6. Proto 与 Gin 的关系

- `proto/user/v1/user.proto` 是 **API Contract**：有哪些接口、参数是什么、
  校验规则是什么（protovalidate）、资源长什么样（AIP 风格的 resource name）；
- Gin 是 **HTTP Runtime**：路由在 `internal/app/router.go` 手动注册。
- Handler 用 protojson 绑定请求、protovalidate 校验，然后把 proto 请求
  翻译成 Service 的普通 Go 函数调用；响应再把领域模型转回 proto 消息。
- proto 的每个 RPC 还携带 `google.api.http` 注解，它只用于 `buf generate`
  产出 `gen/openapi/openapi.yaml`（OpenAPI 3 文档），不参与运行时。

没有引入 grpc-gateway：那是为了"gRPC 服务自动获得 HTTP 接口"，
本项目没有 gRPC 服务，手动注册 12 条路由更直白。

命名约定：JSON 字段与查询参数统一 camelCase（`pageSize` / `pageToken` / `displayName` / `sort` / `desc`）；
`sort` 的**值**仍使用 proto 字段名（`display_name`、`create_time`），
因为那是 `service.go` 白名单映射的排序键，与 JSON 命名无关。

## 7. HTTP 状态码约定

成功路径按"资源创建"与"动作执行"区分：

| 端点性质 | 状态码 | 本项目对应 |
| --- | --- | --- |
| 在资源集合上创建资源 | 201 | `POST /api/v1/users` |
| 查询 / 更新 / 删除 / 凭据颁发 | 200 | `GET·PATCH·DELETE /api/v1/users/:id`、`GET /api/v1/users`、`POST /api/v1/auth/*` |

`/auth/register` 虽然内部创建了 User，但端点定位是"注册并立即换发凭据"——客户端拿到 accessToken 就去访问受保护接口，不会跟进新资源；它与 `/auth/login` 同属凭据颁发，因此共用 200，客户端无需按端点分支。资源创建的语义由面向集合的 `POST /api/v1/users`（201）承担。

201 唯一未满足的是配套惯例：RFC 9110 建议 201 附带 `Location` 指向新资源，本项目暂未发送（响应体的 `name` 字段已含资源名 `users/{id}`）。若客户端需要直接跟随，应补 `Location`，而不是把状态码降级为 200。

错误路径由 `mapError` 统一映射：

```text
Repository / Service 返回领域错误（internal/user/errors.go 哨兵错误）
        ↓
Handler 的 mapError 统一映射：
  ErrUserNotFound        → 404 NOT_FOUND
  ErrEmailAlreadyExists  → 409 CONFLICT
  ErrInvalidPassword     → 401 UNAUTHENTICATED
  ErrInvalidPageToken    → 400 INVALID_ARGUMENT
  ErrInvalidSort         → 400 INVALID_ARGUMENT
  ErrPermissionDenied    → 403 PERMISSION_DENIED
  ErrInvalidRefreshToken → 401 UNAUTHENTICATED
  ErrInvalidResetToken   → 400 INVALID_ARGUMENT
  其他                    → 500 INTERNAL（记录日志，不泄露内部细节）
        ↓
统一错误 JSON：{"error": {"code": "...", "message": "..."}}
```

## 8. 时间与时区约定

所有持久化时间统一使用 UTC，展示层再按用户时区转换。

- **表结构**：时间列统一 `DATETIME(6)`，只存 UTC 字面量。`DATETIME` 不做隐式时区转换，也不受 `TIMESTAMP` 的 2038 上限约束，时区责任完全在应用层。`created_at` / `updated_at` 由 GORM `NowFunc` 显式写入，列上不设数据库默认值，漏写时直接报错。
- **数据库连接**：DSN 设置 `parseTime=True&loc=UTC`，让驱动按 UTC 解析 `DATETIME` 字面量；`time_zone=%27%2B00%3A00%27`（即 `SET time_zone='+00:00'`）把每个连接的会话时区固定为 UTC，保证 `NOW()`、`CURRENT_TIMESTAMP` 等函数以及 DBA 手工执行的语句都按 UTC 解释。`docker-compose.yml` 也给 MySQL 配置了 `TZ=UTC` 与 `--default-time-zone=+00:00`。
- **应用代码**：`time.Now()` 只用于计算时间点（过期、TTL），与进程本地时区无关；需要格式化时统一 `.UTC()`。GORM 通过 `NowFunc` 统一返回 UTC，是 `created_at` / `updated_at` 的唯一来源。
- **日志**：`main.go` 启动时设置 `time.Local = time.UTC`，因此 gin 访问日志、GORM SQL 日志与 slog 输出都是 UTC，可直接与 API 响应里的 `Z` 时间对应。这一行只影响日志格式，不承担数据正确性。
- **API 输出**：`google.protobuf.Timestamp` 由 protojson 输出为带 `Z` 的 RFC 3339 字符串，客户端拿到的是绝对时间点。
- **业务日期**：UTC 的"一天"不等于用户的"一天"。做每日统计、定时提醒时需要额外保存业务时区（IANA ID，如 `Asia/Shanghai`）或业务日期，不能直接拿 UTC 日期当业务日期。

## 9. 一句话总结

> 用最少的文件和最直的依赖方向，把一个"能跑、能测、能讲清楚"的 API 服务组装起来；
> 每引入一个新东西，都要能回答"它解决什么问题、为什么是现在"。
