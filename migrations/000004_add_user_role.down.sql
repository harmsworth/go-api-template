-- 回滚 000004：删除 users.role 字段与索引。
ALTER TABLE users
    DROP KEY idx_users_role,
    DROP COLUMN role;
