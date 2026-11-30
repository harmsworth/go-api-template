# 01 · 模型与迁移 —— 先定义数据结构

## 1. 这一阶段做什么

这一篇只做一件事：**把 Level 2 需要的数据结构定下来**。

具体包括：

- 给 `users` 表加 `role` 字段；
- 新建 `refresh_tokens` 表；
- 新建 `password_reset_tokens` 表；
- 在 Go 里写对应的 GORM Model。

这一步不写 Repository、Service、Handler，只保证“数据库长什么样、Go 结构体长什么样”。

---

## 2. 为什么要做

### 2.1 为什么先做 Model 和迁移

后面所有层都依赖数据结构：

```text
Model / 表结构
  ↓
Repository（按字段读写）
  ↓
Service（按业务规则使用字段）
  ↓
Handler（把字段暴露成 API）
```

如果先写 Service，再回头改表结构，会出现：

- Service 里已经有 `Role`、`TokenHash` 等字段，但数据库没有列；
- 测试用 fake 跑得通，真实 MySQL 却报 `Unknown column`；
- 迁移和 Model 对不上，`Save` 时写错字段。

所以第一步先把表和结构体定死。

### 2.2 依赖谁 / 谁依赖它

```text
migrations/*.sql  ← 数据库结构的唯一真相
internal/user/model.go / refresh_token.go / password_reset.go
        ↑
        ├── Repository
        ├── Service
        └── Handler（通过 Service 间接使用）
```

### 2.3 三张表的分工

| 表 | 作用 |
| -- | ---- |
| `users.role` | 区分普通用户和管理员 |
| `refresh_tokens` | 保存 refresh token 的哈希，支持轮换和吊销 |
| `password_reset_tokens` | 保存密码重置令牌的哈希，一次性消费 |

两个 token 表都只存 **SHA-256 哈希**，不存原始 token。

---

## 3. 手动执行什么命令

先确认数据库可用：

```powershell
docker compose up -d
make migrate-up
```

写完迁移后再执行一次，确认版本：

```powershell
migrate -path migrations -database "mysql://root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27" version
```

期望版本是 `4`（如果从 V1.0 开始，依次执行到 2、3、4）。

---

## 4. 创建/修改什么文件

```text
修改：internal/user/model.go
新增：internal/user/refresh_token.go
新增：internal/user/password_reset.go
新增：migrations/000002_add_refresh_tokens.up.sql
新增：migrations/000002_add_refresh_tokens.down.sql
新增：migrations/000003_add_password_reset_tokens.up.sql
新增：migrations/000003_add_password_reset_tokens.down.sql
新增：migrations/000004_add_user_role.up.sql
新增：migrations/000004_add_user_role.down.sql
```

---

## 5. 把什么代码写进去

### 5.1 修改 `internal/user/model.go`

在 `DisplayName` 后面加：

```go
	// Role 是用户角色，当前只有 user 和 admin。
	// 角色只能由服务端设置，创建/更新接口不接受客户端传入。
	Role string `gorm:"size:20;not null;default:user"`
```

在 `User` 结构体下面加常量：

```go
const (
	// RoleUser 是普通用户，只能操作自己的资源。
	RoleUser = "user"
	// RoleAdmin 是管理员，可以修改和删除其他用户。
	RoleAdmin = "admin"
)
```

### 5.2 新增 `internal/user/refresh_token.go`（本篇只写模型）

```go
package user

import "time"

// RefreshToken 是 refresh token 的持久化结构。
// 数据库只保存 token 的 SHA-256 哈希，原始 token 只出现在响应里。
type RefreshToken struct {
	ID        int64  `gorm:"primaryKey;autoIncrement"`
	UserID    int64  `gorm:"not null;index:idx_refresh_tokens_user_id"`
	TokenHash string `gorm:"size:64;not null;uniqueIndex:idx_refresh_tokens_token_hash"`
	ExpiresAt time.Time
	CreatedAt time.Time
	RevokedAt *time.Time
}

// TableName 显式指定表名，与 migrations/000002_add_refresh_tokens.up.sql 保持一致。
func (RefreshToken) TableName() string { return "refresh_tokens" }
```

> 下一篇 02 会在这个文件里继续追加 Repository 代码。

### 5.3 新增 `internal/user/password_reset.go`（本篇只写模型）

```go
package user

import "time"

// PasswordResetToken 是密码重置令牌的持久化结构。
// 数据库只保存 SHA-256 哈希；UsedAt 非空表示该令牌已经被消费。
type PasswordResetToken struct {
	ID        int64  `gorm:"primaryKey;autoIncrement"`
	UserID    int64  `gorm:"not null;index:idx_password_reset_tokens_user_id"`
	TokenHash string `gorm:"size:64;not null;uniqueIndex:idx_password_reset_tokens_token_hash"`
	ExpiresAt time.Time
	UsedAt    *time.Time
	CreatedAt time.Time
}

// TableName 显式指定表名，与 migrations/000003_add_password_reset_tokens.up.sql 保持一致。
func (PasswordResetToken) TableName() string { return "password_reset_tokens" }
```

### 5.4 新增迁移 `000002_add_refresh_tokens.up.sql`

```sql
-- refresh_tokens 表：保存 refresh token 的哈希，支持轮换与吊销。
-- 客户端持有原始 token，数据库只存 SHA-256 哈希，泄露数据库也无法直接使用。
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

`000002_add_refresh_tokens.down.sql`：

```sql
DROP TABLE IF EXISTS refresh_tokens;
```

### 5.5 新增迁移 `000003_add_password_reset_tokens.up.sql`

```sql
-- password_reset_tokens 表：一次性密码重置令牌。
-- 只存 SHA-256 哈希；used_at 非空表示已经使用过，不能再次使用。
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

`000003_add_password_reset_tokens.down.sql`：

```sql
DROP TABLE IF EXISTS password_reset_tokens;
```

### 5.6 新增迁移 `000004_add_user_role.up.sql`

```sql
-- 给 users 增加 role 字段：普通用户 user，管理员 admin。
-- 现有用户默认都是 user；提升管理员需要运维手动执行 UPDATE。
ALTER TABLE users
    ADD COLUMN role VARCHAR(20) NOT NULL DEFAULT 'user' AFTER display_name,
    ADD KEY idx_users_role (role);
```

`000004_add_user_role.down.sql`：

```sql
ALTER TABLE users
    DROP KEY idx_users_role,
    DROP COLUMN role;
```

---

## 6. 解释关键代码

### 6.1 为什么 `token_hash` 是 `CHAR(64)`

SHA-256 的十六进制表示固定 64 个字符：

```text
sha256("abc") = ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
```

长度永远 64，所以用定长 `CHAR(64)` 比 `VARCHAR` 更合适，也方便加唯一索引。

### 6.2 为什么要 `revoked_at` 和 `used_at`

| 字段 | 含义 |
| ---- | ---- |
| `refresh_tokens.revoked_at` | 非空表示这个 refresh token 已被轮换或吊销 |
| `password_reset_tokens.used_at` | 非空表示这个重置令牌已经被使用过 |

它们让“一次性”“可吊销”变成数据库里可查询的事实，而不是只靠内存状态。

### 6.3 为什么外键要 `ON DELETE CASCADE`

删除用户时：

```sql
DELETE FROM users WHERE id = 3;
```

如果没有级联，`refresh_tokens` / `password_reset_tokens` 会留下无主的 token 记录。
加上 `ON DELETE CASCADE`，这些记录会随用户一起删除。

### 6.4 为什么 `Role` 放 Model 也放迁移

- 迁移 SQL 是数据库结构的唯一真相；
- GORM Model 是 Go 代码读取/写入时的映射。

两边必须一致：

```text
migrations/000004...  role VARCHAR(20) NOT NULL DEFAULT 'user'
model.go              Role string `gorm:"size:20;not null;default:user"`
```

如果不一致，`Save` 时可能写到不存在的列，或者读不到值。

### 6.5 为什么时间列用 `DATETIME(6)` 而不是 `TIMESTAMP(6)`

- `TIMESTAMP` 内部是 32 位秒数，2038 年溢出；`DATETIME` 支持到 9999 年。
- `TIMESTAMP` 会按会话时区自动换算，时区责任一半在数据库；`DATETIME` 只存字面量，时区责任完全在应用。
- 本项目由 GORM 的 `NowFunc` 统一写 UTC，迁移里不设 `DEFAULT` / `ON UPDATE`，漏写时间会直接报错，避免应用时钟与数据库时钟两个来源。
- 连接仍需 `parseTime=True&loc=UTC`，让驱动把 `DATETIME` 按 UTC 解析成 `time.Time`。

---

## 7. 做一个小检查

执行：

```powershell
make migrate-up
migrate -path migrations -database "mysql://root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27" version
go build ./...
```

期望：

- `version` 输出 `4`；
- `go build ./...` 通过；
- 数据库里能看到三张表：

```sql
SHOW TABLES;
-- users
-- refresh_tokens
-- password_reset_tokens
```

如果 `version` 是 `1`，说明迁移文件还没写或没执行；如果是 `dirty`，先修数据库再继续。

---

## 8. 常见错误速查

| 错误 | 后果 |
| ---- | ---- |
| 只写 up.sql，不写 down.sql | `migrate down` 会报错，无法回滚 |
| Model 字段和 SQL 列名/类型不一致 | 运行时报 `Unknown column` 或写入失败 |
| `role` 没有默认值 | 旧用户升级后 `role` 为空，权限判断异常 |
| `token_hash` 用 VARCHAR 且没加唯一索引 | 可能插入重复 token，轮换语义失效 |
| 忘记 `ON DELETE CASCADE` | 删除用户后留下孤儿 token |

---

## 9. 下一篇

表结构已经定好。下一篇 [02 领域错误与存储](./02-errors-and-storage.md) 会写 Repository，
把这三张表的读写封装起来。
