# 时间方案 A：仅应用层写入 UTC（数据库不设默认值）

> 适用范围：`created_at` / `updated_at` 等审计时间列，由应用代码在写入时显式赋值，
> 数据库列定义为 `DATETIME(6) NOT NULL`，不提供 `DEFAULT`，不使用 `ON UPDATE`。

---

## 1. 一句话结论

**应用是唯一的时钟源，数据库只做哑存储。**

只有当「所有写入都必须经过应用」这一前提成立时，本方案才成立；一旦允许 DBA、ETL、其他服务直连写库，就必须要求它们自己写 UTC，否则会直接报错——这是本方案刻意保留的「响亮失败」。

---

## 2. 背景：为什么要把 `TIMESTAMP` 换成 `DATETIME`

本项目当前所有时间列都是 `TIMESTAMP(6)`，链路是：

```text
客户端
  ↑  "2026-11-30T08:00:00.123456Z"
handler.go:173-174   timestamppb.New(u.CreatedAt)
  ↑
model.go:28-29       CreatedAt / UpdatedAt time.Time
  ↑
GORM NowFunc         time.Now().UTC()
  ↑
MySQL 会话时区        time_zone='+00:00'
  ↑
表结构               TIMESTAMP(6)
```

`TIMESTAMP(6)` 有两个硬伤：

| 问题 | 说明 |
| --- | --- |
| 2038 上限 | `TIMESTAMP` 内部是 32 位秒数，最大到 `2038-01-19 03:14:07 UTC` |
| 隐式时区转换 | 写入按会话时区转成 UTC，读取再按会话时区转回来；时区责任一半在数据库 |

`DATETIME(6)` 的取舍正好相反：

| 维度 | `TIMESTAMP(6)` | `DATETIME(6)` |
| --- | --- | --- |
| 取值范围 | 1970 ~ 2038 | 1000 ~ 9999 |
| 存储 | UTC 秒数 | 原样字面量 |
| 读取转换 | 按会话时区转换 | 不转换 |
| 时区责任 | MySQL + 应用 | 完全在应用 |

全球部署需要的是**显式、可预测**，而不是依赖 MySQL 会话变量，因此换成 `DATETIME(6)`。

---

## 3. DDL 与迁移脚本

数据库会整体重建，直接改写现有迁移文件，不新增版本号。

### 3.1 `migrations/000001_create_users.up.sql`

```sql
-- 创建 users 表：第一版唯一的数据表。
-- 字段必须与 internal/user/model.go 中的 GORM Model 保持一致。
-- 时间列统一 DATETIME(6)：只存 UTC 字面量，不做隐式时区转换，且不受 2038 限制。
-- 写入方负责把时间转成 UTC（见 docs/architecture.md 第 8 节）。
CREATE TABLE users (
    id            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    email         VARCHAR(255)    NOT NULL,
    password_hash VARCHAR(255)    NOT NULL,
    display_name  VARCHAR(100)    NOT NULL DEFAULT '',
    created_at    DATETIME(6)     NOT NULL,
    updated_at    DATETIME(6)     NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY idx_users_email (email)
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
```

关键点：`created_at` / `updated_at` **没有** `DEFAULT CURRENT_TIMESTAMP(6)`，也**没有** `ON UPDATE`。

### 3.2 `migrations/000002_add_refresh_tokens.up.sql`

```sql
CREATE TABLE refresh_tokens (
    id         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    user_id    BIGINT UNSIGNED NOT NULL,
    token_hash CHAR(64)        NOT NULL,
    expires_at DATETIME(6)     NOT NULL,
    created_at DATETIME(6)     NOT NULL,
    revoked_at DATETIME(6)     NULL,
    PRIMARY KEY (id),
    UNIQUE KEY idx_refresh_tokens_token_hash (token_hash),
    KEY idx_refresh_tokens_user_id (user_id),
    CONSTRAINT fk_refresh_tokens_user
        FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
```

### 3.3 `migrations/000003_add_password_reset_tokens.up.sql`

```sql
CREATE TABLE password_reset_tokens (
    id         BIGINT UNSIGNED NOT NULL AUTO_INCREMENT,
    user_id    BIGINT UNSIGNED NOT NULL,
    token_hash CHAR(64)        NOT NULL,
    expires_at DATETIME(6)     NOT NULL,
    used_at    DATETIME(6)     NULL,
    created_at DATETIME(6)     NOT NULL,
    PRIMARY KEY (id),
    UNIQUE KEY idx_password_reset_tokens_token_hash (token_hash),
    KEY idx_password_reset_tokens_user_id (user_id),
    CONSTRAINT fk_password_reset_tokens_user
        FOREIGN KEY (user_id) REFERENCES users (id) ON DELETE CASCADE
) ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci;
```

### 3.4 不变的部分

- `000004_add_user_role.up.sql` 无时间列，不改；
- 所有 `.down.sql` 不变；
- `expires_at`、`revoked_at`、`used_at` 本来就由业务显式写入，可空性保持不变。

---

## 4. 对应用代码的影响

### 4.1 GORM 行为

- `gorm.Config.NowFunc` 已经返回 `time.Now().UTC()`（`internal/platform/database/mysql.go:24-26`）；
- `Create` 自动填 `CreatedAt`、`UpdatedAt`；
- `Updates` / `Save` 自动刷新 `UpdatedAt`；
- 由于列是 `NOT NULL` 且无默认值，**如果某次写入忘了设置时间，MySQL 会直接报错**，不会被静默补成数据库当前时间。

### 4.2 测试

- 时间来源是 Go 侧函数，测试中可以替换为固定时间，断言时间字段不需要真实 MySQL；
- 集成测试仍然需要真库，但只验证读写与格式，不依赖数据库默认值行为。

### 4.3 手工 SQL / ETL / 其他服务

- 必须显式提供 `created_at`、`updated_at`，否则插入失败；
- 这会把「时间必须由写入方保证是 UTC」这条规则**强制**落到每条写入路径上；
- 对 DBA 修数来说略麻烦，但换来的是不会出现「一半 UTC、一半本地时间」的混合数据。

### 4.4 需要额外注意的写入点

- 任何未来新增的 `Raw` / `Exec` SQL；
- 数据导入脚本；
- 其他服务直连数据库的场景。

如果这三类场景大量存在，应优先考虑方案 B。

---

## 5. 对数据的影响

### 5.1 一致性

- 全表只有一种时间来源：应用。不存在应用时钟与数据库时钟不一致的问题；
- 多地域部署时，所有实例统一通过 NTP/chrony 对齐 UTC，写入的时间语义一致。

### 5.2 可移植性

- `DATETIME` 不做隐式转换，导出 CSV、同步到数仓、迁移到其他数据库时，时间字面量含义不变；
- 不依赖 MySQL 的 `time_zone` 会话变量，行为可预测。

### 5.3 故障模式

| 场景 | 结果 |
| --- | --- |
| 应用忘了写时间 | 插入失败，立刻暴露 |
| 手工 SQL 没写时间 | 插入失败，立刻暴露 |
| 会话时区不是 UTC | 不影响，因为没有数据库侧时间生成 |
| 应用时钟漂移 | 写入时间偏移，需要监控 NTP 偏差 |

### 5.4 多地域

- 时间戳是绝对时刻，客户端按需转换展示；
- 排序、分页游标、令牌过期判断都基于绝对时刻，不受部署地域影响；
- 需要「用户当地的一天」时，另加 IANA 时区列与 `business_date`，不能拿 UTC 日期代替。

---

## 6. 大厂实践

### 6.1 Google

- API 契约使用 `google.protobuf.Timestamp`，由服务端应用构造；
- 存储层（Bigtable、Spanner 等）只保存值，不替业务决定时间；
- API 设计规范要求时间使用 UTC 绝对时刻，展示层再本地化。

### 6.2 Kubernetes

- `metadata.creationTimestamp` 由 apiserver 写入，etcd 只存储；
- API 层面强制 RFC 3339 UTC，非 UTC 的偏移会被拒绝或规范化；
- 控制器、准入 webhook 都基于 apiserver 写入的时间做判断。

### 6.3 Rails / Django / Hibernate

- Rails ActiveRecord 在应用层维护 `created_at` / `updated_at`；
- Django 的 `auto_now_add` / `auto_now` 在 Python 层赋值；
- Hibernate 的 `@CreationTimestamp` / `@UpdateTimestamp` 在 ORM 层生成；
- 共同点：ORM 负责时间，数据库列通常只有 `NOT NULL`。

### 6.4 Stripe / Meta 类 API

- 对外时间戳由业务系统生成，以 Unix 秒或毫秒输出；
- 存储层不参与时间语义，便于跨语言、跨存储保持一致。

### 6.5 共同规律

**业务发生时间由产生业务事件的那一层生成。** 谁最清楚「这件事何时发生」，就由谁写时间。

---

## 7. 业内实践与流派

| 流派 | 典型代表 | 时间由谁生成 | 适用场景 |
| --- | --- | --- | --- |
| 应用/ORM 生成 | Rails、Django、Hibernate、多数微服务 | 应用 | 应用是唯一写入方、多语言、多存储 |
| 数据库默认值 | DBA 主导的 MySQL/PostgreSQL 业务系统 | 数据库 | 手工 SQL 多、需要数据库级审计 |
| 数据库提交时间戳 | Spanner、CockroachDB | 数据库提交时刻 | 分布式事务排序、强一致审计 |
| 应用 + 数仓入库时间双轨 | 数据平台 | 业务时间应用写，`load_time` 数据库写 | 数仓、审计、回溯 |

本方案属于第一类。它的行业共识是：**存储层不应替业务解释时间**。

---

## 8. 优缺点

### 优点

- 单一时间源，不存在双时钟；
- `DATETIME` 无隐式转换，行为完全可预测；
- 漏写时间立即报错，问题不会被掩盖；
- 单元测试可注入时钟；
- 跨库、跨数仓、跨云迁移成本低。

### 缺点 / 成本

- 所有写入路径（包括手工 SQL、ETL）都必须显式写 UTC；
- 对不熟悉约定的运维同学不够「顺手」；
- 没有数据库侧的「最后写入时间」真值，审计需依赖应用日志或额外的 `load_time` 列。

---

## 9. 什么时候不该选它

- 存在大量手工修数、数据导入、其他服务直连写库，且无法保证这些路径写 UTC；
- 审计要求「数据库必须能独立证明写入时间」，不接受应用提供的时间；
- 团队没有统一 NTP，应用节点时钟漂移明显。

出现以上任一情况，应优先考虑「保留数据库默认值」的方案。

---

## 10. 与本项目的契合度

| 现状 | 契合度 | 说明 |
| --- | --- | --- |
| `NowFunc` 返回 UTC | 高 | 已经是事实上的唯一时钟源 |
| 所有写入走 GORM Repository | 高 | 没有绕过应用的写入路径 |
| `time.Local = time.UTC` | 中 | 只影响日志，不承担数据正确性 |
| DSN `parseTime=True&loc=UTC` | 高 | `DATETIME` 仍需要它按 UTC 解析 |
| 游标分页 `formatDBTime` | 高 | 输出格式与 `DATETIME(6)` 字面量匹配 |
| API 输出 `protobuf.Timestamp` | 高 | 与列类型无关，继续输出 RFC 3339 `Z` |

结论：本项目只有 GORM 一条写入路径，非常适合本方案。

---

## 11. 落地清单

### 11.1 迁移

| 文件 | 行 | 改动 |
| --- | --- | --- |
| `migrations/000001_create_users.up.sql` | L8-L9 | `TIMESTAMP(6) ... DEFAULT ...` → `DATETIME(6) NOT NULL` |
| `migrations/000002_add_refresh_tokens.up.sql` | L7-L9 | 三列改 `DATETIME(6)`；`created_at` 去掉默认值 |
| `migrations/000003_add_password_reset_tokens.up.sql` | L7-L9 | 三列改 `DATETIME(6)`；`created_at` 去掉默认值 |

### 11.2 文档

| 文件 | 位置 | 改动 |
| --- | --- | --- |
| `docs/architecture.md` | L120-L129 | 重写第 8 节：`DATETIME(6)`、无 2038、时区责任在应用 |
| `docs/level1/05-migrate.md` | L64-L65、L133 | DDL 与选型解释改为 `DATETIME(6)` |
| `docs/level1/03-config.md` | L125 | `parseTime` 解释改为 `DATETIME`；说明 `time_zone` 只影响函数 |
| `docs/level1/04-mysql.md` | L49-L70、L96-L100、L132 | 补 `TZ=UTC` 与 `--default-time-zone`；`NowFunc` 说明调整 |
| `docs/level1/12-main-manual-wiring.md` | L100-L102、L176-L178 | 明确 `time.Local` 只影响日志 |
| `docs/level1/14-run-and-check.md` | L93-L94 | 说明 `Z` 来自 UTC 存储与 `loc=UTC` |
| `docs/level2/01-model-and-migrations.md` | L178-L180、L204-L206 | DDL 改 `DATETIME(6)` 并补选型说明 |
| `.codebuddy/rules/schema-and-contract/RULE.mdc` | L16 | 时间列约定改为 `DATETIME(6)` |

### 11.3 不改

- `internal/user/model.go`、`service.go`、`handler.go`、`repository*.go`；
- `proto/` 与 `gen/`；
- `configs/config.yaml`、`docker-compose.yml`、`Makefile`。

---

## 12. 验证

```powershell
docker compose down -v
docker compose up -d
docker exec -it go-api-template-mysql mysql -uroot -p123456 -e "CREATE DATABASE IF NOT EXISTS todo_x CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;"

make migrate-up
docker exec -it go-api-template-mysql mysql -uroot -p123456 -e "SHOW CREATE TABLE todo_x.users\G"
# 预期：created_at / updated_at 为 datetime(6) NOT NULL，无 DEFAULT

gofmt -l .
go build ./...
go vet ./...
go test ./...

$env:MYSQL_TEST_DSN = "root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27"
go test ./internal/user/ -run "TestUserRepository|TestTokenRepositories" -v
```

注册用户后确认响应中的 `createTime` / `updateTime` 形如 `2026-11-30T08:00:00.123456Z`。
