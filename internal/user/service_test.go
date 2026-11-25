package user

import (
	"cmp"
	"context"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeRepository 是手写的内存版 Repository，专门用于测试。
// 不引入 mockgen 等自动生成工具——这么小的接口，手写更直观。
type fakeRepository struct {
	users  map[int64]*User
	emails map[string]int64 // email -> id
	nextID int64
}

func newFakeRepository() *fakeRepository {
	return &fakeRepository{
		users:  map[int64]*User{},
		emails: map[string]int64{},
	}
}

func (f *fakeRepository) Create(_ context.Context, u *User) error {
	if _, exists := f.emails[u.Email]; exists {
		return ErrEmailAlreadyExists
	}
	f.nextID++
	clone := *u
	clone.ID = f.nextID
	if clone.Role == "" {
		clone.Role = RoleUser
	}
	f.users[clone.ID] = &clone
	f.emails[clone.Email] = clone.ID
	u.ID = clone.ID
	u.Role = clone.Role
	return nil
}

func (f *fakeRepository) FindByID(_ context.Context, id int64) (*User, error) {
	u, ok := f.users[id]
	if !ok {
		return nil, ErrUserNotFound
	}
	clone := *u
	return &clone, nil
}

func (f *fakeRepository) FindByEmail(_ context.Context, email string) (*User, error) {
	id, ok := f.emails[email]
	if !ok {
		return nil, ErrUserNotFound
	}
	clone := *f.users[id]
	return &clone, nil
}

// List 在内存里模拟 Repository 的过滤、排序和 keyset 分页语义。
func (f *fakeRepository) List(_ context.Context, query ListQuery) ([]*User, error) {
	all := make([]*User, 0, len(f.users))
	for id := int64(1); id <= f.nextID; id++ {
		if u, ok := f.users[id]; ok {
			clone := *u
			all = append(all, &clone)
		}
	}

	if query.Email != "" {
		filtered := make([]*User, 0, len(all))
		for _, u := range all {
			if u.Email == query.Email {
				filtered = append(filtered, u)
			}
		}
		all = filtered
	}
	if query.DisplayName != "" {
		filtered := make([]*User, 0, len(all))
		for _, u := range all {
			if u.DisplayName == query.DisplayName {
				filtered = append(filtered, u)
			}
		}
		all = filtered
	}

	sort.SliceStable(all, func(i, j int) bool {
		c := compareFieldForTest(all[i], all[j], query.OrderField)
		if c == 0 {
			c = cmp.Compare(all[i].ID, all[j].ID)
		}
		if query.OrderDesc {
			return c > 0
		}
		return c < 0
	})

	if query.After != nil {
		index := 0
		for index < len(all) {
			c := compareCursorForTest(all[index], query.After, query.OrderField)
			if (!query.OrderDesc && c > 0) || (query.OrderDesc && c < 0) {
				break
			}
			index++
		}
		all = all[index:]
	}

	if query.Limit >= 0 && len(all) > query.Limit {
		all = all[:query.Limit]
	}
	return all, nil
}

func (f *fakeRepository) Update(_ context.Context, u *User) error {
	if _, ok := f.users[u.ID]; !ok {
		return ErrUserNotFound
	}
	clone := *u
	f.users[u.ID] = &clone
	return nil
}

func (f *fakeRepository) Delete(_ context.Context, id int64) error {
	u, ok := f.users[id]
	if !ok {
		return ErrUserNotFound
	}
	delete(f.users, id)
	delete(f.emails, u.Email)
	return nil
}

func compareFieldForTest(a, b *User, field string) int {
	switch field {
	case "id":
		return cmp.Compare(a.ID, b.ID)
	case "email":
		return strings.Compare(a.Email, b.Email)
	case "display_name":
		return strings.Compare(a.DisplayName, b.DisplayName)
	case "created_at":
		return a.CreatedAt.Compare(b.CreatedAt)
	case "updated_at":
		return a.UpdatedAt.Compare(b.UpdatedAt)
	default:
		return 0
	}
}

func compareCursorForTest(u *User, cursor *Cursor, field string) int {
	if field == "id" {
		return cmp.Compare(u.ID, cursor.ID)
	}
	value := sortValueForTest(u, field)
	if value != cursor.SortValue {
		return strings.Compare(value, cursor.SortValue)
	}
	return cmp.Compare(u.ID, cursor.ID)
}

func sortValueForTest(u *User, field string) string {
	switch field {
	case "email":
		return u.Email
	case "display_name":
		return u.DisplayName
	case "created_at":
		return formatDBTime(u.CreatedAt)
	case "updated_at":
		return formatDBTime(u.UpdatedAt)
	default:
		return ""
	}
}

// fakeRefreshTokenRepository 是内存版 RefreshTokenRepository。
type fakeRefreshTokenRepository struct {
	tokens map[string]*RefreshToken
	nextID int64
}

func newFakeRefreshTokenRepository() *fakeRefreshTokenRepository {
	return &fakeRefreshTokenRepository{tokens: map[string]*RefreshToken{}}
}

func (f *fakeRefreshTokenRepository) Create(_ context.Context, token *RefreshToken) error {
	f.nextID++
	clone := *token
	clone.ID = f.nextID
	f.tokens[clone.TokenHash] = &clone
	token.ID = clone.ID
	return nil
}

func (f *fakeRefreshTokenRepository) FindByHash(_ context.Context, tokenHash string) (*RefreshToken, error) {
	token, ok := f.tokens[tokenHash]
	if !ok {
		return nil, ErrRefreshTokenNotFound
	}
	clone := *token
	return &clone, nil
}

func (f *fakeRefreshTokenRepository) Rotate(_ context.Context, oldHash string, next *RefreshToken) error {
	old, ok := f.tokens[oldHash]
	if !ok {
		return ErrRefreshTokenNotFound
	}
	now := time.Now()
	if old.RevokedAt != nil || !now.Before(old.ExpiresAt) {
		return ErrRefreshTokenNotFound
	}
	old.RevokedAt = &now

	f.nextID++
	clone := *next
	clone.ID = f.nextID
	f.tokens[clone.TokenHash] = &clone
	next.ID = clone.ID
	return nil
}

func (f *fakeRefreshTokenRepository) RevokeByHash(_ context.Context, tokenHash string) error {
	token, ok := f.tokens[tokenHash]
	if !ok {
		return nil
	}
	if token.RevokedAt == nil {
		now := time.Now()
		token.RevokedAt = &now
	}
	return nil
}

func (f *fakeRefreshTokenRepository) RevokeAllForUser(_ context.Context, userID int64) error {
	now := time.Now()
	for _, token := range f.tokens {
		if token.UserID == userID && token.RevokedAt == nil {
			token.RevokedAt = &now
		}
	}
	return nil
}

// fakePasswordResetRepository 是内存版 PasswordResetRepository。
type fakePasswordResetRepository struct {
	tokens map[string]*PasswordResetToken
	nextID int64
}

func newFakePasswordResetRepository() *fakePasswordResetRepository {
	return &fakePasswordResetRepository{tokens: map[string]*PasswordResetToken{}}
}

func (f *fakePasswordResetRepository) Create(_ context.Context, token *PasswordResetToken) error {
	f.nextID++
	clone := *token
	clone.ID = f.nextID
	f.tokens[clone.TokenHash] = &clone
	token.ID = clone.ID
	return nil
}

func (f *fakePasswordResetRepository) Consume(_ context.Context, tokenHash string) (int64, error) {
	token, ok := f.tokens[tokenHash]
	if !ok {
		return 0, ErrResetTokenNotFound
	}
	now := time.Now()
	if token.UsedAt != nil || !now.Before(token.ExpiresAt) {
		return 0, ErrResetTokenNotFound
	}
	token.UsedAt = &now
	return token.UserID, nil
}

// fakeTokenIssuer 是手写的 TokenIssuer，让 Service 测试不依赖真实 JWT。
type fakeTokenIssuer struct{}

func (fakeTokenIssuer) Issue(userID int64) (string, error) {
	return "access-token-" + strconv.FormatInt(userID, 10), nil
}

// fakeMailSender 记录最近一封重置邮件，测试里可以直接取出 token。
type fakeMailSender struct {
	to    string
	token string
	err   error
}

func (m *fakeMailSender) SendPasswordReset(_ context.Context, to, token string) error {
	m.to = to
	m.token = token
	return m.err
}

type testEnv struct {
	svc     Service
	repo    *fakeRepository
	refresh *fakeRefreshTokenRepository
	reset   *fakePasswordResetRepository
	mail    *fakeMailSender
}

func newTestEnv() *testEnv {
	repo := newFakeRepository()
	refresh := newFakeRefreshTokenRepository()
	reset := newFakePasswordResetRepository()
	mail := &fakeMailSender{}
	return &testEnv{
		svc:     NewService(repo, refresh, reset, fakeTokenIssuer{}, mail, time.Hour),
		repo:    repo,
		refresh: refresh,
		reset:   reset,
		mail:    mail,
	}
}

func newTestService() Service { return newTestEnv().svc }

func TestServiceRegisterSuccess(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()

	pair, u, err := svc.Register(ctx, "alice@example.com", "password123", "Alice")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	if pair == nil || pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Fatalf("注册成功应同时返回 access/refresh token，实际 %+v", pair)
	}
	if u.ID != 1 {
		t.Fatalf("第一个用户 ID 应为 1，实际 %d", u.ID)
	}
	if u.PasswordHash == "password123" || u.PasswordHash == "" {
		t.Fatal("密码必须被哈希，不能存明文")
	}
	if u.Role != RoleUser {
		t.Fatalf("注册用户角色应为 %q，实际 %q", RoleUser, u.Role)
	}
}

func TestServiceRegisterDuplicateEmail(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()

	if _, _, err := svc.Register(ctx, "bob@example.com", "password123", "Bob"); err != nil {
		t.Fatalf("第一次注册失败: %v", err)
	}
	if _, _, err := svc.Register(ctx, "bob@example.com", "password456", "Bob2"); err == nil {
		t.Fatal("重复邮箱注册应返回错误")
	} else if err != ErrEmailAlreadyExists {
		t.Fatalf("错误应为 ErrEmailAlreadyExists，实际 %v", err)
	}
}

func TestServiceLoginSuccess(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()

	if _, _, err := svc.Register(ctx, "carl@example.com", "password123", "Carl"); err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	pair, u, err := svc.Login(ctx, "carl@example.com", "password123")
	if err != nil {
		t.Fatalf("登录失败: %v", err)
	}
	if pair == nil || pair.AccessToken == "" || pair.RefreshToken == "" || u.ID != 1 {
		t.Fatalf("登录应返回双 token 和用户，实际 pair=%+v id=%d", pair, u.ID)
	}
}

func TestServiceLoginWrongPassword(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()

	if _, _, err := svc.Register(ctx, "dave@example.com", "password123", "Dave"); err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	if _, _, err := svc.Login(ctx, "dave@example.com", "wrong-password"); err != ErrInvalidPassword {
		t.Fatalf("密码错误应返回 ErrInvalidPassword，实际 %v", err)
	}
	if _, _, err := svc.Login(ctx, "nobody@example.com", "password123"); err != ErrInvalidPassword {
		t.Fatalf("邮箱不存在也应返回 ErrInvalidPassword，实际 %v", err)
	}
}

func TestServiceChangePassword(t *testing.T) {
	svc := newTestService()
	ctx := context.Background()

	pair, _, err := svc.Register(ctx, "erin@example.com", "old-password", "Erin")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	if err := svc.ChangePassword(ctx, 1, 1, "wrong-current", "new-password"); err != ErrInvalidPassword {
		t.Fatalf("当前密码错误应返回 ErrInvalidPassword，实际 %v", err)
	}
	if err := svc.ChangePassword(ctx, 1, 1, "old-password", "new-password"); err != nil {
		t.Fatalf("修改密码失败: %v", err)
	}

	// 修改密码后，之前签发的 refresh token 必须失效。
	if _, _, err := svc.Refresh(ctx, pair.RefreshToken); err != ErrInvalidRefreshToken {
		t.Fatalf("改密后旧 refresh token 应失效，实际 %v", err)
	}

	if _, _, err := svc.Login(ctx, "erin@example.com", "old-password"); err != ErrInvalidPassword {
		t.Fatalf("旧密码应失效，实际 %v", err)
	}
	if _, _, err := svc.Login(ctx, "erin@example.com", "new-password"); err != nil {
		t.Fatalf("新密码应能登录: %v", err)
	}
}

func TestServiceListUsersPagination(t *testing.T) {
	env := newTestEnv()
	ctx := context.Background()

	for i := 0; i < 5; i++ {
		email := "p" + strconv.Itoa(i) + "@example.com"
		if _, _, err := env.svc.Register(ctx, email, "password123", "P"+strconv.Itoa(i)); err != nil {
			t.Fatalf("注册失败: %v", err)
		}
	}

	users, next, err := env.svc.ListUsers(ctx, 2, "", "", "", "", false)
	if err != nil {
		t.Fatalf("第一页查询失败: %v", err)
	}
	if len(users) != 2 || next == "" {
		t.Fatalf("第一页应返回 2 条且有 next token，实际 %d 条 next=%q", len(users), next)
	}
	if next == "2" {
		t.Fatal("next_page_token 必须是不透明令牌，不能是明文 offset")
	}
	if users[0].ID != 1 {
		t.Fatalf("应按 id 升序返回，实际第一条 ID=%d", users[0].ID)
	}
	cursor, err := decodePageToken(next)
	if err != nil {
		t.Fatalf("next_page_token 应能解码为 cursor: %v", err)
	}
	if cursor.ID != 2 || cursor.OrderField != "id" {
		t.Fatalf("cursor 应指向最后一条 id=2，实际 %+v", cursor)
	}

	users, next, err = env.svc.ListUsers(ctx, 2, next, "", "", "", false)
	if err != nil {
		t.Fatalf("第二页查询失败: %v", err)
	}
	if len(users) != 2 || next == "" {
		t.Fatalf("第二页应返回 2 条且有 next token，实际 %d 条 next=%q", len(users), next)
	}
	if users[0].ID != 3 {
		t.Fatalf("第二页应从 id=3 开始，实际 %d", users[0].ID)
	}

	users, next, err = env.svc.ListUsers(ctx, 2, next, "", "", "", false)
	if err != nil {
		t.Fatalf("第三页查询失败: %v", err)
	}
	if len(users) != 1 || next != "" {
		t.Fatalf("最后一页应返回 1 条且没有 next token，实际 %d 条 next=%q", len(users), next)
	}

	// 非法 page_token 返回领域错误。
	if _, _, err := env.svc.ListUsers(ctx, 2, "not-a-token", "", "", "", false); err != ErrInvalidPageToken {
		t.Fatalf("非法 page_token 应返回 ErrInvalidPageToken，实际 %v", err)
	}

	// 把按 id 排序的 token 用到其他排序字段上，应被拒绝。
	_, tokenForID, err := env.svc.ListUsers(ctx, 2, "", "", "", "id", false)
	if err != nil {
		t.Fatalf("按 id 查询失败: %v", err)
	}
	if _, _, err := env.svc.ListUsers(ctx, 2, tokenForID, "", "", "email", true); err != ErrInvalidPageToken {
		t.Fatalf("跨排序字段复用 token 应返回 ErrInvalidPageToken，实际 %v", err)
	}
}

func TestServiceListUsersFilterAndOrder(t *testing.T) {
	env := newTestEnv()
	ctx := context.Background()

	for _, name := range []string{"Bravo", "Alpha", "Charlie"} {
		email := strings.ToLower(name) + "@example.com"
		if _, _, err := env.svc.Register(ctx, email, "password123", name); err != nil {
			t.Fatalf("注册失败: %v", err)
		}
	}

	users, _, err := env.svc.ListUsers(ctx, 10, "", "", "Bravo", "", false)
	if err != nil {
		t.Fatalf("过滤查询失败: %v", err)
	}
	if len(users) != 1 || users[0].DisplayName != "Bravo" {
		t.Fatalf("应按 display_name 精确过滤，实际 %+v", users)
	}

	// 两个过滤参数同时传时按 AND 组合。
	users, _, err = env.svc.ListUsers(ctx, 10, "", "alpha@example.com", "Alpha", "", false)
	if err != nil {
		t.Fatalf("AND 过滤查询失败: %v", err)
	}
	if len(users) != 1 || users[0].Email != "alpha@example.com" {
		t.Fatalf("AND 过滤应只返回 alpha，实际 %+v", users)
	}
	users, _, err = env.svc.ListUsers(ctx, 10, "", "alpha@example.com", "Bravo", "", false)
	if err != nil {
		t.Fatalf("AND 过滤不匹配查询失败: %v", err)
	}
	if len(users) != 0 {
		t.Fatalf("AND 过滤不匹配时应返回 0 条，实际 %+v", users)
	}

	users, _, err = env.svc.ListUsers(ctx, 10, "", "", "", "email", true)
	if err != nil {
		t.Fatalf("排序查询失败: %v", err)
	}
	if len(users) != 3 {
		t.Fatalf("应返回 3 条，实际 %d", len(users))
	}
	if users[0].Email != "charlie@example.com" {
		t.Fatalf("email desc 第一条应是 charlie，实际 %q", users[0].Email)
	}

	if _, _, err := env.svc.ListUsers(ctx, 10, "", "", "", "password", false); err != ErrInvalidSort {
		t.Fatalf("非法 sort 应返回 ErrInvalidSort，实际 %v", err)
	}
}

func TestServiceRefreshTokenRotation(t *testing.T) {
	env := newTestEnv()
	ctx := context.Background()

	pair, _, err := env.svc.Register(ctx, "refresh@example.com", "password123", "Refresh")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	next, u, err := env.svc.Refresh(ctx, pair.RefreshToken)
	if err != nil {
		t.Fatalf("刷新失败: %v", err)
	}
	if next.AccessToken == "" || next.RefreshToken == "" || next.RefreshToken == pair.RefreshToken {
		t.Fatalf("刷新应返回全新的双 token，实际 %+v", next)
	}
	if u.Email != "refresh@example.com" {
		t.Fatalf("刷新应返回用户信息，实际 %+v", u)
	}

	// 旧 refresh token 已轮换，必须立即失效。
	if _, _, err := env.svc.Refresh(ctx, pair.RefreshToken); err != ErrInvalidRefreshToken {
		t.Fatalf("旧 refresh token 应失效，实际 %v", err)
	}
	// 新 refresh token 仍然可用。
	if _, _, err := env.svc.Refresh(ctx, next.RefreshToken); err != nil {
		t.Fatalf("新 refresh token 应可用: %v", err)
	}
	// 不存在的 token。
	if _, _, err := env.svc.Refresh(ctx, "does-not-exist"); err != ErrInvalidRefreshToken {
		t.Fatalf("未知 refresh token 应返回 ErrInvalidRefreshToken，实际 %v", err)
	}
}

func TestServicePasswordReset(t *testing.T) {
	env := newTestEnv()
	ctx := context.Background()

	pair, _, err := env.svc.Register(ctx, "reset@example.com", "old-password", "Reset")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	// 不存在的邮箱也必须返回成功，避免枚举。
	if err := env.svc.RequestPasswordReset(ctx, "nobody@example.com"); err != nil {
		t.Fatalf("未知邮箱请求重置不应报错: %v", err)
	}
	if env.mail.token != "" {
		t.Fatal("未知邮箱不应发送邮件")
	}

	if err := env.svc.RequestPasswordReset(ctx, "reset@example.com"); err != nil {
		t.Fatalf("请求重置失败: %v", err)
	}
	if env.mail.to != "reset@example.com" || env.mail.token == "" {
		t.Fatalf("应发送带 token 的重置邮件，实际 to=%q token=%q", env.mail.to, env.mail.token)
	}

	if err := env.svc.ResetPassword(ctx, env.mail.token, "new-password"); err != nil {
		t.Fatalf("重置密码失败: %v", err)
	}
	// 重置密码后，旧 refresh token 必须失效。
	if _, _, err := env.svc.Refresh(ctx, pair.RefreshToken); err != ErrInvalidRefreshToken {
		t.Fatalf("重置密码后旧 refresh token 应失效，实际 %v", err)
	}
	if _, _, err := env.svc.Login(ctx, "reset@example.com", "old-password"); err != ErrInvalidPassword {
		t.Fatalf("旧密码应失效，实际 %v", err)
	}
	if _, _, err := env.svc.Login(ctx, "reset@example.com", "new-password"); err != nil {
		t.Fatalf("新密码应能登录: %v", err)
	}

	// 令牌一次性：再次使用必须失败。
	if err := env.svc.ResetPassword(ctx, env.mail.token, "another-password"); err != ErrInvalidResetToken {
		t.Fatalf("重置令牌应一次性，实际 %v", err)
	}
}

func TestServiceLogout(t *testing.T) {
	env := newTestEnv()
	ctx := context.Background()

	pair, _, err := env.svc.Register(ctx, "logout@example.com", "password123", "Logout")
	if err != nil {
		t.Fatalf("注册失败: %v", err)
	}

	if err := env.svc.Logout(ctx, pair.RefreshToken); err != nil {
		t.Fatalf("退出登录失败: %v", err)
	}
	// 退出后 refresh token 立即失效。
	if _, _, err := env.svc.Refresh(ctx, pair.RefreshToken); err != ErrInvalidRefreshToken {
		t.Fatalf("退出后 refresh token 应失效，实际 %v", err)
	}
	// 重复退出应当幂等成功。
	if err := env.svc.Logout(ctx, pair.RefreshToken); err != nil {
		t.Fatalf("重复退出应成功: %v", err)
	}
}

func TestServiceRoleAuthorization(t *testing.T) {
	env := newTestEnv()
	ctx := context.Background()

	if _, _, err := env.svc.Register(ctx, "admin@example.com", "password123", "Admin"); err != nil {
		t.Fatalf("注册管理员失败: %v", err)
	}
	if _, _, err := env.svc.Register(ctx, "member@example.com", "password123", "Member"); err != nil {
		t.Fatalf("注册普通用户失败: %v", err)
	}

	// 普通用户不能改、删别人。
	if _, err := env.svc.UpdateUser(ctx, 1, 2, "Hacked"); err != ErrPermissionDenied {
		t.Fatalf("普通用户改他人应返回 ErrPermissionDenied，实际 %v", err)
	}
	if err := env.svc.DeleteUser(ctx, 1, 2); err != ErrPermissionDenied {
		t.Fatalf("普通用户删他人应返回 ErrPermissionDenied，实际 %v", err)
	}
	if member, _ := env.repo.FindByID(ctx, 2); member.DisplayName != "Member" {
		t.Fatalf("越权请求不应修改数据，实际 %q", member.DisplayName)
	}

	// 提升为管理员后可以改、删别人。
	env.repo.users[1].Role = RoleAdmin
	if _, err := env.svc.UpdateUser(ctx, 1, 2, "RenamedByAdmin"); err != nil {
		t.Fatalf("管理员改他人失败: %v", err)
	}
	if err := env.svc.DeleteUser(ctx, 1, 2); err != nil {
		t.Fatalf("管理员删他人失败: %v", err)
	}

	// 管理员也不能绕过 current_password 改别人的密码。
	if _, _, err := env.svc.Register(ctx, "another@example.com", "password123", "Another"); err != nil {
		t.Fatalf("注册失败: %v", err)
	}
	if err := env.svc.ChangePassword(ctx, 1, 3, "password123", "new-password"); err != ErrPermissionDenied {
		t.Fatalf("管理员改他人密码应返回 ErrPermissionDenied，实际 %v", err)
	}
}
