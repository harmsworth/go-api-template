# 14 · 复盘 —— 把 Level 2 装进脑子里

## 1. 这一阶段做什么

不写新代码。把 Level 2 的改动按层回顾一遍：

- 每层负责什么；
- 哪些地方是刻意取舍；
- 怎么判断自己真的掌握了；
- 后续可以往哪里升级。

---

## 2. 为什么要做

零散地改文件容易“改完就忘”。复盘要回答三个问题：

1. 这个改动解决什么问题？
2. 为什么放在这一层，而不是别的层？
3. 如果换个项目，哪些结论可以复用？

---

## 3. 手动执行什么命令

```powershell
gofmt -l .
go build ./...
go vet ./...
go test ./...
buf lint
```

全部通过后再往下读。

---

## 4. 创建/修改什么文件

```text
无。本篇是复盘。
```

---

## 5. 全项目分层图

```text
HTTP 请求
  ↓
Router（internal/app/router.go）
  ↓
JWTAuth（internal/user/middleware.go）
  ↓ 认证：你是谁；失败必须 c.Abort()
Handler（internal/user/handler.go）
  ↓ bind protojson
  ↓ protovalidate
  ↓ actorAndTarget
  ↓ Service 调用
  ↓ mapError
Service（internal/user/service.go）
  ↓ TokenPair / Refresh / Reset
  ↓ ListUsers / resolveSortField
  ↓ authorizeTarget
  ↓ 领域错误
Repository（repository.go / refresh_token.go / password_reset.go）
  ↓ GORM + 条件 UPDATE / 事务
MySQL
```

依赖方向始终单向：

```text
Handler → Service → Repository → GORM → MySQL
```

---

## 6. 四个关键取舍问答

### 6.1 为什么 Refresh Token 不用 JWT

JWT 无状态，服务端不能主动吊销、不能一次性轮换。
Refresh Token 用不透明随机串 + 数据库哈希：

- 可以吊销；
- 可以轮换；
- 数据库泄露也不能直接使用。

### 6.2 为什么密码重置对未知邮箱也返回 200

如果返回 404，攻击者可以批量试探：

```text
email=a@x → 200
email=b@x → 404  ← 说明 b 没注册
```

统一 200 可以防止邮箱枚举。

### 6.3 为什么分页用 keyset 而不是 offset

offset 深翻页要扫过前面所有行：

```sql
LIMIT 20 OFFSET 100000
```

keyset 用：

```sql
WHERE id > 上一页最后一条
```

成本恒定，且翻页期间增删不会重/漏。

### 6.4 为什么管理员不能改别人密码

改密码需要本人 + `currentPassword`。
管理员不知道别人的当前密码，绕过它就等于账号接管。
管理员应该让用户走密码重置邮件流程。

---

## 7. 学习自检清单

合上文档，试着回答：

- [ ] `RoleUser` / `RoleAdmin` 在哪里定义？默认值是什么？
- [ ] 为什么 refresh token 只存 SHA-256 哈希？
- [ ] `Rotate` 为什么必须用事务和条件 UPDATE？
- [ ] 退出登录为什么吊销 refresh token，而不是 access token？
- [ ] 为什么重复退出也要返回成功？
- [ ] 改密/重置密码后为什么要 `RevokeAllForUser`？
- [ ] 为什么 `RequestPasswordReset` 对未知邮箱返回 nil？
- [ ] `ListQuery` 每个字段对应 SQL 的什么？
- [ ] 非 id 排序时为什么需要 id tie-breaker？
- [ ] 为什么 `page_token` 要记录 order/desc？
- [ ] 过滤字段拆成固定参数后，为什么过滤值仍然必须走占位符？
- [ ] `Service` 接口为什么定义在 `handler.go`？
- [ ] `authorizeTarget` 为什么放在 Service，而不是 Handler？
- [ ] 为什么认证失败必须 `c.Abort()`，只 `return` 会怎样？
- [ ] 管理员改他人密码为什么仍然 403？
- [ ] 提升 admin 后为什么旧 access token 立即生效？

能答出 12 条以上，说明主线已经掌握。

---

## 8. 常见坑汇总

| 坑 | 后果 |
| -- | ---- |
| proto 改了但没 `buf generate` | Handler 编译失败 |
| 迁移只写 up 不写 down | 无法回滚 |
| Model 和迁移字段不一致 | 运行时报 Unknown column |
| Service 接口改了但 Handler 调用点没改 | 编译失败 |
| refresh token 存明文 | 数据库泄露即可冒用 |
| 刷新不轮换 | 旧 token 可长期复用 |
| 重置 token 不一次性 | 同一封邮件可反复重置 |
| 分页继续用 offset/COUNT | 深翻页慢，可能重/漏 |
| filter/order 字段不白名单 | SQL 注入 |
| 认证失败只 return 不 Abort | 401 后 Handler 继续写库 |
| 管理员可改他人密码 | 账号接管风险 |
| 日志打印请求体/密码/token | 敏感信息泄露 |

---

## 9. 文档同步点

Level 2 的代码改动已经同步到了这些文档：

- `docs/architecture.md`：请求旅程、错误映射、platform 能力；
- `docs/next-step.md`：Level 2 完成状态与实现说明；
- `docs/pagination-tokens.md`：offset → keyset cursor；
- `README.md` / `README.en.md`：技术栈与后续扩展。

本系列入口是 [00 总览](./00-overview.md)。

---

## 10. 下一步去哪

Level 2 完成后，可以按需继续：

| 方向 | 什么时候做 |
| ---- | ---------- |
| Redis | 需要跨请求缓存或 token 黑名单时 |
| 真实邮件 SMTP | 需要生产环境发送重置邮件时 |
| Metrics / Tracing | 需要看 QPS、延迟、跨服务调用时 |
| Wire | main.go 组装复杂到难以维护时 |
| gRPC / grpc-gateway | 出现非 HTTP 的服务间调用时 |

原则仍然是：

> **需求出现以后再引入工具，而不是先把所有工具装上。**

详见 `docs/next-step.md`。
