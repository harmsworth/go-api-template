-- 给 users 增加 role 字段：普通用户 user，管理员 admin。
-- 现有用户默认都是 user；提升管理员需要运维手动执行 UPDATE（见 docs/next-step.md）。
ALTER TABLE users
    ADD COLUMN role VARCHAR(20) NOT NULL DEFAULT 'user' AFTER display_name,
    ADD KEY idx_users_role (role);
