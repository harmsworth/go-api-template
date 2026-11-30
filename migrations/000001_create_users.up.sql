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
