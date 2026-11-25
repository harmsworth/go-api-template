package user

import (
	"context"
	"time"

	"gorm.io/gorm"
)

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

// passwordResetRepository 是基于 GORM 的实现。
type passwordResetRepository struct {
	db *gorm.DB
}

// NewPasswordResetRepository 创建密码重置令牌的 Repository 实现。
func NewPasswordResetRepository(db *gorm.DB) PasswordResetRepository {
	return &passwordResetRepository{db: db}
}

func (r *passwordResetRepository) Create(ctx context.Context, token *PasswordResetToken) error {
	return r.db.WithContext(ctx).Create(token).Error
}

// Consume 原子地消费一个重置令牌并返回它所属的 userID。
//
// 用一条带条件的 UPDATE 完成“检查 + 标记已使用”：
// 只有 used_at IS NULL 且未过期的令牌才会被更新，并发请求中只有一个能拿到 RowsAffected=1。
func (r *passwordResetRepository) Consume(ctx context.Context, tokenHash string) (int64, error) {
	now := time.Now()
	var userID int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&PasswordResetToken{}).
			Where("token_hash = ? AND used_at IS NULL AND expires_at > ?", tokenHash, now).
			Update("used_at", now)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrResetTokenNotFound
		}
		return tx.Model(&PasswordResetToken{}).
			Where("token_hash = ?", tokenHash).
			Pluck("user_id", &userID).Error
	})
	if err != nil {
		return 0, err
	}
	return userID, nil
}
