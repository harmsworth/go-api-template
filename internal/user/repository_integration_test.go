package user

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// TestUserRepositoryIntegration 是 Repository + 真实 MySQL 的集成测试。
//
// 运行前提（详见 docs/level1/13-testing.md）：
//  1. 本地 MySQL 已启动（docker compose up -d 或本机 MySQL）
//  2. 迁移已执行（make migrate-up），否则表不存在
//  3. 设置环境变量 MYSQL_TEST_DSN，例如（PowerShell）：
//     $env:MYSQL_TEST_DSN = "root:123456@tcp(localhost:3306)/todo_x?charset=utf8mb4&parseTime=True&loc=UTC&time_zone=%27%2B00%3A00%27"
//
// 未设置 MYSQL_TEST_DSN 时测试自动跳过，保证 go test ./... 在任何机器都能通过。
// 这不是 Testcontainers 那类重量级方案，就是一个“有真实 MySQL 就跑”的普通测试。
func TestUserRepositoryIntegration(t *testing.T) {
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("未设置 MYSQL_TEST_DSN，跳过集成测试")
	}

	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接 MySQL 失败: %v", err)
	}

	repo := NewRepository(db)
	ctx := context.Background()

	// 用纳秒时间戳拼邮箱，保证测试可以反复运行。
	email := fmt.Sprintf("it-%d@example.com", time.Now().UnixNano())

	// Create
	u := &User{Email: email, PasswordHash: "fake-hash", DisplayName: "集成测试"}
	if err := repo.Create(ctx, u); err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	if u.ID == 0 {
		t.Fatal("Create 后应回填自增主键 ID")
	}

	// FindByEmail
	got, err := repo.FindByEmail(ctx, email)
	if err != nil {
		t.Fatalf("FindByEmail 失败: %v", err)
	}
	if got.ID != u.ID || got.DisplayName != "集成测试" {
		t.Fatalf("FindByEmail 结果不符: %+v", got)
	}

	// FindByID
	byID, err := repo.FindByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("FindByID 失败: %v", err)
	}
	if byID.Email != email {
		t.Fatalf("FindByID 结果不符: %+v", byID)
	}

	// Update
	byID.DisplayName = "已改名"
	if err := repo.Update(ctx, byID); err != nil {
		t.Fatalf("Update 失败: %v", err)
	}
	after, err := repo.FindByID(ctx, u.ID)
	if err != nil {
		t.Fatalf("Update 后查询失败: %v", err)
	}
	if after.DisplayName != "已改名" {
		t.Fatalf("Update 未生效: %+v", after)
	}

	// List
	users, err := repo.List(ctx, ListQuery{Limit: 10, OrderField: "id"})
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if len(users) < 1 {
		t.Fatalf("List 应至少返回 1 条，实际 len=%d", len(users))
	}

	// 重复邮箱应返回 ErrEmailAlreadyExists。
	if err := repo.Create(ctx, &User{Email: email, PasswordHash: "x", DisplayName: "dup"}); !errors.Is(err, ErrEmailAlreadyExists) {
		t.Fatalf("重复邮箱应返回 ErrEmailAlreadyExists，实际 %v", err)
	}

	// Delete + NotFound
	if err := repo.Delete(ctx, u.ID); err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	if _, err := repo.FindByID(ctx, u.ID); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("删除后查询应返回 ErrUserNotFound，实际 %v", err)
	}
}

// TestUserRepositoryQueryIntegration 验证真实 MySQL 上的过滤、排序与 keyset 分页。
func TestUserRepositoryQueryIntegration(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	ctx := context.Background()

	suffix := time.Now().UnixNano()
	emails := []string{
		fmt.Sprintf("q-a-%d@example.com", suffix),
		fmt.Sprintf("q-b-%d@example.com", suffix),
		fmt.Sprintf("q-c-%d@example.com", suffix),
	}
	var ids []int64
	for _, email := range emails {
		u := &User{Email: email, PasswordHash: "fake-hash", DisplayName: "查询测试"}
		if err := repo.Create(ctx, u); err != nil {
			t.Fatalf("Create 失败: %v", err)
		}
		ids = append(ids, u.ID)
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_ = repo.Delete(ctx, id)
		}
	})

	// 精确过滤。
	got, err := repo.List(ctx, ListQuery{
		Limit:      10,
		OrderField: "id",
		Email:      emails[1],
	})
	if err != nil {
		t.Fatalf("过滤查询失败: %v", err)
	}
	if len(got) != 1 || got[0].Email != emails[1] {
		t.Fatalf("过滤结果不符: %+v", got)
	}

	// 非 id 字段倒序：只断言这三条测试数据之间的相对顺序。
	all, err := repo.List(ctx, ListQuery{Limit: 100, OrderField: "email", OrderDesc: true})
	if err != nil {
		t.Fatalf("倒序查询失败: %v", err)
	}
	var seen []string
	for _, u := range all {
		for _, email := range emails {
			if u.Email == email {
				seen = append(seen, email)
			}
		}
	}
	if len(seen) != 3 || seen[2] != emails[0] {
		t.Fatalf("email desc 顺序不符: %v", seen)
	}

	// keyset 分页：第二页的 id 必须全部大于第一页最后一条。
	first, err := repo.List(ctx, ListQuery{Limit: 2, OrderField: "id"})
	if err != nil || len(first) != 2 {
		t.Fatalf("第一页查询失败: len=%d err=%v", len(first), err)
	}
	second, err := repo.List(ctx, ListQuery{
		Limit:      2,
		OrderField: "id",
		After:      &Cursor{ID: first[len(first)-1].ID, OrderField: "id"},
	})
	if err != nil {
		t.Fatalf("第二页查询失败: %v", err)
	}
	for _, u := range second {
		if u.ID <= first[len(first)-1].ID {
			t.Fatalf("第二页不应包含已翻过的记录: firstLast=%d secondID=%d", first[len(first)-1].ID, u.ID)
		}
	}
}

// TestTokenRepositoriesIntegration 验证 refresh token 轮换与重置令牌一次性消费的真实 SQL。
func TestTokenRepositoriesIntegration(t *testing.T) {
	db := openTestDB(t)
	repo := NewRepository(db)
	refreshRepo := NewRefreshTokenRepository(db)
	resetRepo := NewPasswordResetRepository(db)
	ctx := context.Background()

	suffix := time.Now().UnixNano()
	u := &User{
		Email:        fmt.Sprintf("token-%d@example.com", suffix),
		PasswordHash: "fake-hash",
		DisplayName:  "Token",
	}
	if err := repo.Create(ctx, u); err != nil {
		t.Fatalf("Create 失败: %v", err)
	}
	t.Cleanup(func() { _ = repo.Delete(ctx, u.ID) })

	// refresh token：创建 → 查询 → 轮换 → 旧 token 失效。
	oldHash := hashToken(fmt.Sprintf("old-%d", suffix))
	if err := refreshRepo.Create(ctx, &RefreshToken{
		UserID:    u.ID,
		TokenHash: oldHash,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("创建 refresh token 失败: %v", err)
	}
	if _, err := refreshRepo.FindByHash(ctx, oldHash); err != nil {
		t.Fatalf("查询 refresh token 失败: %v", err)
	}

	nextHash := hashToken(fmt.Sprintf("next-%d", suffix))
	if err := refreshRepo.Rotate(ctx, oldHash, &RefreshToken{
		UserID:    u.ID,
		TokenHash: nextHash,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("轮换 refresh token 失败: %v", err)
	}
	old, err := refreshRepo.FindByHash(ctx, oldHash)
	if err != nil || old.RevokedAt == nil {
		t.Fatalf("旧 refresh token 应被标记吊销: %+v err=%v", old, err)
	}
	if err := refreshRepo.Rotate(ctx, oldHash, &RefreshToken{
		UserID:    u.ID,
		TokenHash: hashToken(fmt.Sprintf("again-%d", suffix)),
		ExpiresAt: time.Now().Add(time.Hour),
	}); !errors.Is(err, ErrRefreshTokenNotFound) {
		t.Fatalf("重复轮换应失败，实际 %v", err)
	}

	// 改密/重置时吊销该用户全部有效 refresh token。
	if err := refreshRepo.RevokeAllForUser(ctx, u.ID); err != nil {
		t.Fatalf("吊销用户 refresh token 失败: %v", err)
	}
	next, err := refreshRepo.FindByHash(ctx, nextHash)
	if err != nil || next.RevokedAt == nil {
		t.Fatalf("RevokeAllForUser 应吊销新 refresh token: %+v err=%v", next, err)
	}

	// 退出登录：按哈希吊销指定 token，且幂等。
	logoutHash := hashToken(fmt.Sprintf("logout-%d", suffix))
	if err := refreshRepo.Create(ctx, &RefreshToken{
		UserID:    u.ID,
		TokenHash: logoutHash,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("创建 logout refresh token 失败: %v", err)
	}
	if err := refreshRepo.RevokeByHash(ctx, logoutHash); err != nil {
		t.Fatalf("RevokeByHash 失败: %v", err)
	}
	loggedOut, err := refreshRepo.FindByHash(ctx, logoutHash)
	if err != nil || loggedOut.RevokedAt == nil {
		t.Fatalf("退出的 refresh token 应被吊销: %+v err=%v", loggedOut, err)
	}
	if err := refreshRepo.RevokeByHash(ctx, logoutHash); err != nil {
		t.Fatalf("重复 RevokeByHash 应幂等成功: %v", err)
	}

	// password reset token：一次性消费。
	resetHash := hashToken(fmt.Sprintf("reset-%d", suffix))
	if err := resetRepo.Create(ctx, &PasswordResetToken{
		UserID:    u.ID,
		TokenHash: resetHash,
		ExpiresAt: time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("创建重置令牌失败: %v", err)
	}
	userID, err := resetRepo.Consume(ctx, resetHash)
	if err != nil || userID != u.ID {
		t.Fatalf("消费重置令牌失败: userID=%d err=%v", userID, err)
	}
	if _, err := resetRepo.Consume(ctx, resetHash); !errors.Is(err, ErrResetTokenNotFound) {
		t.Fatalf("重复消费重置令牌应失败，实际 %v", err)
	}
}

// openTestDB 读取 MYSQL_TEST_DSN 并连接测试数据库；未设置时跳过测试。
func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("未设置 MYSQL_TEST_DSN，跳过集成测试")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("连接 MySQL 失败: %v", err)
	}
	return db
}
