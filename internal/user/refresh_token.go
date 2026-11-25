package user

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
)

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

// refreshTokenRepository 是基于 GORM 的实现。
type refreshTokenRepository struct {
	db *gorm.DB
}

// NewRefreshTokenRepository 创建 refresh token 的 Repository 实现。
func NewRefreshTokenRepository(db *gorm.DB) RefreshTokenRepository {
	return &refreshTokenRepository{db: db}
}

func (r *refreshTokenRepository) Create(ctx context.Context, token *RefreshToken) error {
	return r.db.WithContext(ctx).Create(token).Error
}

func (r *refreshTokenRepository) FindByHash(ctx context.Context, tokenHash string) (*RefreshToken, error) {
	var token RefreshToken
	if err := r.db.WithContext(ctx).Where("token_hash = ?", tokenHash).First(&token).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrRefreshTokenNotFound
		}
		return nil, err
	}
	return &token, nil
}

// RevokeByHash 吊销指定的 refresh token。
// 不存在或已经吊销时也返回 nil，保证退出登录是幂等操作。
func (r *refreshTokenRepository) RevokeByHash(ctx context.Context, tokenHash string) error {
	now := time.Now()
	return r.db.WithContext(ctx).
		Model(&RefreshToken{}).
		Where("token_hash = ? AND revoked_at IS NULL", tokenHash).
		Update("revoked_at", now).Error
}

// RevokeAllForUser 吊销某个用户所有仍然有效的 refresh token。
func (r *refreshTokenRepository) RevokeAllForUser(ctx context.Context, userID int64) error {
	now := time.Now()
	return r.db.WithContext(ctx).
		Model(&RefreshToken{}).
		Where("user_id = ? AND revoked_at IS NULL", userID).
		Update("revoked_at", now).Error
}

// Rotate 在一个事务里完成“吊销旧 token + 写入新 token”。
// 只有旧 token 仍然有效（未吊销、未过期）时才会成功；
// 并发使用同一个 refresh token 时，只有一个事务能成功。
func (r *refreshTokenRepository) Rotate(ctx context.Context, oldHash string, next *RefreshToken) error {
	now := time.Now()
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&RefreshToken{}).
			Where("token_hash = ? AND revoked_at IS NULL AND expires_at > ?", oldHash, now).
			Update("revoked_at", now)
		if result.Error != nil {
			// 数据库执行失败（连接、死锁、SQL 错误等），原样返回交给上层按 500 处理。
			return result.Error
		}
		if result.RowsAffected == 0 {
			// SQL 成功但没命中任何行：token 不存在、已吊销、已过期，
			// 或被并发请求抢先轮换，统一按无效 token 处理。
			return ErrRefreshTokenNotFound
		}
		return tx.Create(next).Error
	})
}
