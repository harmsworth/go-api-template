# 后续升级路线（按需引入）

核心原则：

> **需求出现以后，再引入工具解决需求；而不是先把所有工具装上。**

每个 Level 里的每一项，都应该在你真正遇到对应需求的那天再加入。
加入之前先问：它解决什么问题？能不能用更少的代码解决？

---

## Level 1：基础模板（V1.0，已完成）

- User CRUD（Create / Get / List / Update / Delete）
- Register / Login / Change Password
- JWT Access Token（HS256，单 token，无刷新）
- golang-migrate 管理 schema
- proto-first 契约 + protovalidate

## 当前进度

| 项                        | 状态         | 说明                                                                                                                              |
| ------------------------- | ------------ | --------------------------------------------------------------------------------------------------------------------------------- |
| V1.0 基础模板             | 已完成       | tag `v0.1.0`：User CRUD + Register/Login/ChangePassword + JWT + golang-migrate + proto 契约                                         |
| 资源属主校验（授权）      | **已完成**   | tag `v0.2.0`。仅三个写接口：`PATCH /users/:id`、`DELETE /users/:id`、`POST /users/:id/password`。实现记录见 [level2/09-service-authorization.md](./level2/09-service-authorization.md) |
| Refresh Token             | **已完成**   | `refresh_tokens` 表 + `POST /auth/refresh`、`POST /auth/logout`；注册/登录返回双 token，刷新时轮换，旧 token 立即失效 |
| Password Reset            | **已完成**   | `password_reset_tokens` 表 + `POST /auth/request-password-reset`、`POST /auth/reset-password`；令牌一次性、30 分钟过期，开发环境邮件写日志 |
| 分页增强（opaque token）  | **已完成**   | page_token 改为 base64 编码的 keyset cursor，不再使用明文 offset；翻页不再执行 COUNT                                                |
| Filtering / Ordering      | **已完成**   | 列表支持独立参数 `email` / `display_name`（精确匹配，AND）与 `sort` / `desc`（单字段 + 升降序），排序字段走白名单，过滤值走参数占位符 |
| 角色 / 管理员权限         | **已完成**   | `users.role`（user/admin）；管理员可改、删其他用户，但不能替他人改密码；权限判断在 Service 层返回领域错误                            |
| OpenAPI 3 文档            | **已完成**   | 由 proto 的 `google.api.http` 注解生成 `gen/openapi/openapi.yaml`，路径与 `router.go` 保持一致                                       |
| 时间与时区统一            | **已完成**   | tag `v0.4.0`。时间列 `TIMESTAMP(6)` → `DATETIME(6)`，消除 2038 上限与隐式时区转换；GORM `NowFunc` 写 UTC，DSN、容器与日志三处固定 UTC |

> Level 2 六项已全部落地，tag `v0.3.0`：属主校验、Refresh Token、Password Reset、opaque 分页、过滤排序、角色权限。
>
> 只读接口 `GET /users` 和 `GET /users/:id` 仍保持"登录即可读"，未做属主授权；是否收紧属于产品决策。
>
> 管理员目前没有"提升角色"的 API：模板不内置默认管理员账号，避免默认高权限凭据。
> 需要管理员时，运维手动执行 `UPDATE users SET role = 'admin' WHERE email = '...'`。

## Level 2：认证与查询的补全（已完成，tag `v0.3.0`）

| 项                         | 状态与实现说明                                                                                                                                                                                                                                                                 |
| -------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Refresh Token              | **已完成**。Access Token 有效期默认 1 小时，Refresh Token 默认 7 天；注册/登录返回双 token，`POST /auth/refresh` 轮换、`POST /auth/logout` 幂等吊销，旧 token 立即失效。token 只存 SHA-256 哈希，轮换在事务里完成；修改/重置密码会吊销该用户全部 refresh token。步骤见 [level2/06-service-credentials.md](./level2/06-service-credentials.md) |
| 资源属主校验（授权）       | **已完成**（仅三个写接口）。`PATCH /users/:id`、`DELETE /users/:id`、`POST /users/:id/password` 都要求登录；路径 id 与 JWT 身份不符返回 403 `PERMISSION_DENIED`；Context 缺少 userID 视为服务端装配错误，返回 500。实现记录见 [level2/09-service-authorization.md](./level2/09-service-authorization.md) |
| Password Reset（忘记密码） | **已完成**。`POST /auth/request-password-reset` 生成一次性令牌（30 分钟过期，只存 SHA-256 哈希），通过 `MailSender` 发送；开发环境用 `platform/mail.LogSender` 写日志。`POST /auth/reset-password` 消费令牌并设置新密码，重复使用返回 400。步骤见 [level2/07-service-password-reset.md](./level2/07-service-password-reset.md) |
| 分页增强                   | **已完成**。page_token 改为 base64 编码的 keyset cursor，不再使用明文 offset，也不再执行 COUNT；token 与 `sort`/`desc` 绑定，跨排序字段复用会被拒绝。原理见 [pagination-tokens.md](./pagination-tokens.md)，步骤见 [level2/08-query-layer.md](./level2/08-query-layer.md) |
| Filtering / Ordering       | **已完成**。`ListUsers` 支持独立参数 `email` / `display_name`（精确匹配，同时传时 AND）与 `sort` / `desc`（单字段 + 升降序）；排序字段走白名单映射到固定数据库列，过滤值统一使用参数占位符，避免 SQL 注入。步骤见 [level2/08-query-layer.md](./level2/08-query-layer.md) |
| 角色 / 管理员权限          | **已完成**。`users.role` 默认 `user`；管理员可修改、删除其他用户，普通用户只能操作自己；权限判断下沉到 Service 层，越权返回 `ErrPermissionDenied` → 403。管理员不能替他人改密码，改密码仍要求本人 + current_password。步骤见 [level2/09-service-authorization.md](./level2/09-service-authorization.md) |

## Level 3：外部依赖

| 项             | 什么时候引入                                                                                      |
| -------------- | ------------------------------------------------------------------------------------------------- |
| Redis          | 需要"跨请求缓存"或"存储会话黑名单"时。加 `internal/platform/redis/`，依赖注入方式与 database 相同 |
| Email          | **接口已就绪**：`MailSender` + `internal/platform/mail/LogSender`（开发环境写日志）。生产接入 SMTP/邮件服务时新增一个实现，并在 main.go 替换注入即可，业务层不用改 |
| Object Storage | 有头像/附件需求时。同样从一个小接口开始                                                           |

## Level 4：可观测性

| 项                       | 什么时候引入                                                    |
| ------------------------ | --------------------------------------------------------------- |
| 结构化日志统一           | 现在是 slog + gin.Logger 混用；请求量大后可把 gin 日志接入 slog |
| Metrics（Prometheus）    | 需要看 QPS/延迟/错误率时。注意：引入即意味着要跑一个 Prometheus |
| Tracing（OpenTelemetry） | 出现跨服务调用、需要追踪一条请求经过哪些层时                    |

## Level 5：工程化升级

| 项                               | 什么时候引入                                            |
| -------------------------------- | ------------------------------------------------------- |
| Wire 等 DI 框架                  | main.go 的组装代码长到难以一眼看懂时                    |
| gRPC / grpc-gateway              | 出现非 HTTP 的服务间调用时                              |
| golangci-lint                    | 想要更严格的静态检查时（当前只有 go vet）               |
| http.Server 全量超时             | 去掉反代裸跑公网时，按 [traffic-protection.md](./traffic-protection.md) 场景 A 补全四个超时与 body 上限 |
| 多 Feature 拆分 / 更细的模块边界 | 单个 Feature 内部开始拥挤时，先考虑拆文件，再考虑拆模块 |

---

## 引入新东西时的通用步骤

1. 在 proto 契约层先设计（如果它影响 API）；
2. 加 `internal/platform/<name>/` 或 Feature 内部的新文件；
3. 在 main.go 手动构造并注入——这个流程与现有模板完全一致；
4. 补一条 `docs/architecture.md` 的说明，说明为什么引入。
