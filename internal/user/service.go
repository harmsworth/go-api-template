package user

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Repository 是 Service 依赖的存储接口，由消费者（Service）定义在这里。
// 方法集只包含 Service 实际用到的方法，不暴露 GORM 的任何概念；
// repository.go 里的实现隐式满足它，测试里用 fakeRepository 替换它。
type Repository interface {
	Create(ctx context.Context, u *User) error
	FindByID(ctx context.Context, id int64) (*User, error)
	FindByEmail(ctx context.Context, email string) (*User, error)
	List(ctx context.Context, query ListQuery) ([]*User, error)
	Update(ctx context.Context, u *User) error
	Delete(ctx context.Context, id int64) error
}

// RefreshTokenRepository 是 refresh token 的存储接口。
type RefreshTokenRepository interface {
	Create(ctx context.Context, token *RefreshToken) error
	FindByHash(ctx context.Context, tokenHash string) (*RefreshToken, error)
	Rotate(ctx context.Context, oldHash string, next *RefreshToken) error
	// RevokeByHash 吊销指定的 refresh token；不存在或已吊销时返回 nil（幂等）。
	RevokeByHash(ctx context.Context, tokenHash string) error
	// RevokeAllForUser 吊销某个用户所有仍然有效的 refresh token。
	RevokeAllForUser(ctx context.Context, userID int64) error
}

// PasswordResetRepository 是密码重置令牌的存储接口。
type PasswordResetRepository interface {
	Create(ctx context.Context, token *PasswordResetToken) error
	// Consume 原子地消费令牌并返回它所属的 userID。
	Consume(ctx context.Context, tokenHash string) (int64, error)
}

// TokenIssuer 是 Service 对“签发 token”能力的最小依赖（一个方法）。
// jwt.Manager 天然满足它；测试里可以用 fake 替代。
// 这不是过度抽象：它让 Service 不 import 具体的 jwt 实现。
type TokenIssuer interface {
	Issue(userID int64) (string, error)
}

// MailSender 是 Service 对“发送密码重置邮件”能力的最小依赖。
// 开发环境用 platform/mail.LogSender 实现，生产可替换成 SMTP 实现。
type MailSender interface {
	SendPasswordReset(ctx context.Context, to, token string) error
}

const (
	defaultPageSize = 20
	maxPageSize     = 100

	// resetTokenTTL 是密码重置令牌的有效期。
	resetTokenTTL = 30 * time.Minute
)

// Cursor 是 opaque page_token 解码后的锚点。
// 默认按 id 排序时只用到 ID；按其他字段排序时，SortValue 保存上一页最后一条的排序值。
type Cursor struct {
	// ID 是上一页最后一条记录的数据库主键，永远参与锚点比较。
	ID int64
	// SortValue 是上一页最后一条记录在排序字段上的值；按 id 排序时为空。
	SortValue string
	// OrderField 是生成该 token 时使用的数据库排序列，用于翻页时校验排序一致性。
	OrderField string
	// OrderDesc 表示生成该 token 时的排序方向；false=ASC，true=DESC。
	OrderDesc bool
}

// ListQuery 是 Service 传给 Repository 的查询参数。
// 排序字段名只能是 Service 白名单里映射出的固定数据库列；过滤字段固定为两列，避免拼接用户输入。
type ListQuery struct {
	// Limit 是本页最多返回的条数，对应 SQL 的 LIMIT。
	Limit int
	// After 是上一页最后一条记录的锚点；nil 表示第一页。
	After *Cursor
	// Email 是精确匹配的邮箱；空字符串表示该条件不参与过滤。
	Email string
	// DisplayName 是精确匹配的昵称；空字符串表示该条件不参与过滤。
	DisplayName string
	// OrderField 是排序的数据库列名，只能来自 Service 白名单；默认是 "id"。
	OrderField string
	// OrderDesc 表示是否降序；false=ASC，true=DESC。
	OrderDesc bool
}

// TokenPair 是一次凭据颁发的结果：短期的 access token + 长期的 refresh token。
type TokenPair struct {
	AccessToken  string
	RefreshToken string
}

// orderableFields 是排序字段白名单。
// key 是 API 层字段名，value 是数据库列名。
var orderableFields = map[string]string{
	"id":           "id",
	"name":         "id",
	"email":        "email",
	"display_name": "display_name",
	"create_time":  "created_at",
	"update_time":  "updated_at",
}

// service 是业务规则的具体实现（未导出）。
// 对外的 Service 接口由消费者 Handler 定义在 handler.go。
type service struct {
	repo          Repository
	refreshTokens RefreshTokenRepository
	resetTokens   PasswordResetRepository
	tokens        TokenIssuer
	mail          MailSender
	refreshTTL    time.Duration
}

// NewService 是普通的 Go 构造函数，不使用任何 DI 框架。
// 返回接口而不是具体类型：具体类型 service 未导出，包外也写不出它的名字。
func NewService(
	repo Repository,
	refreshTokens RefreshTokenRepository,
	resetTokens PasswordResetRepository,
	tokens TokenIssuer,
	mail MailSender,
	refreshTTL time.Duration,
) Service {
	if refreshTTL <= 0 {
		refreshTTL = 24 * 7 * time.Hour
	}
	return &service{
		repo:          repo,
		refreshTokens: refreshTokens,
		resetTokens:   resetTokens,
		tokens:        tokens,
		mail:          mail,
		refreshTTL:    refreshTTL,
	}
}

// CreateUser 按业务规则创建用户（注册内部也复用它）。
func (s *service) CreateUser(ctx context.Context, email, password, displayName string) (*User, error) {
	hash, err := hashPassword(password)
	if err != nil {
		return nil, err
	}
	u := &User{
		Email:        email,
		PasswordHash: hash,
		DisplayName:  displayName,
		Role:         RoleUser,
	}
	if err := s.repo.Create(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *service) GetUser(ctx context.Context, id int64) (*User, error) {
	return s.repo.FindByID(ctx, id)
}

// ListUsers 处理分页、过滤与排序。
//
// page_token 是不透明令牌：客户端不能解析，也不能与不同的排序参数混用。
// 分页采用 keyset 方式，不做 COUNT，避免深翻页的 OFFSET 开销。
func (s *service) ListUsers(
	ctx context.Context,
	pageSize int,
	pageToken, email, displayName, sort string,
	desc bool,
) ([]*User, string, error) {
	if pageSize <= 0 {
		pageSize = defaultPageSize
	}
	pageSize = min(pageSize, maxPageSize)

	orderField, err := resolveSortField(sort)
	if err != nil {
		return nil, "", err
	}

	var after *Cursor
	if pageToken != "" {
		after, err = decodePageToken(pageToken)
		if err != nil {
			return nil, "", err
		}
		// 不允许把按 A 字段排序的 token 用到 B 字段排序上，否则锚点没有意义。
		if after.OrderField != orderField || after.OrderDesc != desc {
			return nil, "", ErrInvalidPageToken
		}
	}

	users, err := s.repo.List(ctx, ListQuery{
		Limit:       pageSize,
		After:       after,
		Email:       email,
		DisplayName: displayName,
		OrderField:  orderField,
		OrderDesc:   desc,
	})
	if err != nil {
		return nil, "", err
	}

	next := ""
	// keyset 分页不再查询 total：本页拿满 pageSize 条就认为可能还有下一页。
	// 最后一页恰好凑满时会多一次空页请求，这是用一次廉价请求换掉一次 COUNT。
	if len(users) == pageSize {
		last := users[len(users)-1]
		next = encodePageToken(&Cursor{
			ID:         last.ID,
			SortValue:  sortValueOf(last, orderField),
			OrderField: orderField,
			OrderDesc:  desc,
		})
	}
	return users, next, nil
}

// UpdateUser 修改昵称。管理员可以修改任意用户，普通用户只能修改自己。
func (s *service) UpdateUser(ctx context.Context, actorID, targetID int64, displayName string) (*User, error) {
	u, err := s.authorizeTarget(ctx, actorID, targetID)
	if err != nil {
		return nil, err
	}
	u.DisplayName = displayName
	if err := s.repo.Update(ctx, u); err != nil {
		return nil, err
	}
	return u, nil
}

// DeleteUser 删除用户。管理员可以删除任意用户，普通用户只能删除自己。
func (s *service) DeleteUser(ctx context.Context, actorID, targetID int64) error {
	if _, err := s.authorizeTarget(ctx, actorID, targetID); err != nil {
		return err
	}
	return s.repo.Delete(ctx, targetID)
}

// Register 自助注册：创建用户并直接签发凭据（自动登录）。
func (s *service) Register(ctx context.Context, email, password, displayName string) (*TokenPair, *User, error) {
	u, err := s.CreateUser(ctx, email, password, displayName)
	if err != nil {
		return nil, nil, err
	}
	pair, err := s.issueTokens(ctx, u.ID)
	if err != nil {
		return nil, nil, err
	}
	return pair, u, nil
}

// Login 校验邮箱密码，成功则返回凭据。
// “邮箱不存在”与“密码错误”统一返回 ErrInvalidPassword，
// 不向外部泄露某个邮箱是否已注册。
func (s *service) Login(ctx context.Context, email, password string) (*TokenPair, *User, error) {
	u, err := s.repo.FindByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, nil, ErrInvalidPassword
		}
		return nil, nil, err
	}
	if !passwordMatches(u.PasswordHash, password) {
		return nil, nil, ErrInvalidPassword
	}
	pair, err := s.issueTokens(ctx, u.ID)
	if err != nil {
		return nil, nil, err
	}
	return pair, u, nil
}

// Refresh 轮换 refresh token：旧 token 立即失效，同时返回新的 access + refresh token。
func (s *service) Refresh(ctx context.Context, rawToken string) (*TokenPair, *User, error) {
	if rawToken == "" {
		return nil, nil, ErrInvalidRefreshToken
	}

	oldHash := hashToken(rawToken)
	stored, err := s.refreshTokens.FindByHash(ctx, oldHash)
	if err != nil {
		if errors.Is(err, ErrRefreshTokenNotFound) {
			return nil, nil, ErrInvalidRefreshToken
		}
		return nil, nil, err
	}
	if stored.RevokedAt != nil || !time.Now().Before(stored.ExpiresAt) {
		return nil, nil, ErrInvalidRefreshToken
	}

	u, err := s.repo.FindByID(ctx, stored.UserID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, nil, ErrInvalidRefreshToken
		}
		return nil, nil, err
	}

	access, err := s.tokens.Issue(u.ID)
	if err != nil {
		return nil, nil, err
	}
	newRaw, newHash, err := newOpaqueToken()
	if err != nil {
		return nil, nil, err
	}
	next := &RefreshToken{
		UserID:    u.ID,
		TokenHash: newHash,
		ExpiresAt: time.Now().Add(s.refreshTTL),
	}
	if err := s.refreshTokens.Rotate(ctx, oldHash, next); err != nil {
		if errors.Is(err, ErrRefreshTokenNotFound) {
			return nil, nil, ErrInvalidRefreshToken
		}
		return nil, nil, err
	}
	return &TokenPair{AccessToken: access, RefreshToken: newRaw}, u, nil
}

// Logout 吊销客户端当前持有的 refresh token。
// 重复调用也返回成功，方便客户端在网络异常后重试。
func (s *service) Logout(ctx context.Context, rawToken string) error {
	if rawToken == "" {
		return nil
	}
	return s.refreshTokens.RevokeByHash(ctx, hashToken(rawToken))
}

// ChangePassword 校验当前密码后设置新密码。
// 这一操作只允许本人执行，管理员也不能绕过 currentPassword 改别人的密码。
func (s *service) ChangePassword(ctx context.Context, actorID, targetID int64, currentPassword, newPassword string) error {
	if actorID != targetID {
		return ErrPermissionDenied
	}
	u, err := s.repo.FindByID(ctx, targetID)
	if err != nil {
		return err
	}
	if !passwordMatches(u.PasswordHash, currentPassword) {
		return ErrInvalidPassword
	}
	hash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	u.PasswordHash = hash
	if err := s.repo.Update(ctx, u); err != nil {
		return err
	}
	// 密码变了，之前签发的 refresh token 全部作废，避免旧凭据继续续期。
	return s.refreshTokens.RevokeAllForUser(ctx, u.ID)
}

// RequestPasswordReset 为指定邮箱生成一次性重置令牌并发送邮件。
// 邮箱不存在时也返回成功，避免调用方枚举已注册邮箱。
func (s *service) RequestPasswordReset(ctx context.Context, email string) error {
	u, err := s.repo.FindByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil
		}
		return err
	}

	rawToken, tokenHash, err := newOpaqueToken()
	if err != nil {
		return err
	}
	token := &PasswordResetToken{
		UserID:    u.ID,
		TokenHash: tokenHash,
		ExpiresAt: time.Now().Add(resetTokenTTL),
	}
	if err := s.resetTokens.Create(ctx, token); err != nil {
		return err
	}
	return s.mail.SendPasswordReset(ctx, u.Email, rawToken)
}

// ResetPassword 用一次性令牌设置新密码。
func (s *service) ResetPassword(ctx context.Context, rawToken, newPassword string) error {
	if rawToken == "" {
		return ErrInvalidResetToken
	}

	hash, err := hashPassword(newPassword)
	if err != nil {
		return err
	}
	userID, err := s.resetTokens.Consume(ctx, hashToken(rawToken))
	if err != nil {
		if errors.Is(err, ErrResetTokenNotFound) {
			return ErrInvalidResetToken
		}
		return err
	}

	u, err := s.repo.FindByID(ctx, userID)
	if err != nil {
		return err
	}
	u.PasswordHash = hash
	if err := s.repo.Update(ctx, u); err != nil {
		return err
	}
	// 密码重置通常发生在账号可能已泄露时，必须让旧 refresh token 同步失效。
	return s.refreshTokens.RevokeAllForUser(ctx, u.ID)
}

// issueTokens 签发 access token，并生成、持久化一个 refresh token。
func (s *service) issueTokens(ctx context.Context, userID int64) (*TokenPair, error) {
	access, err := s.tokens.Issue(userID)
	if err != nil {
		return nil, err
	}
	rawToken, tokenHash, err := newOpaqueToken()
	if err != nil {
		return nil, err
	}
	token := &RefreshToken{
		UserID:    userID,
		TokenHash: tokenHash,
		ExpiresAt: time.Now().Add(s.refreshTTL),
	}
	if err := s.refreshTokens.Create(ctx, token); err != nil {
		return nil, err
	}
	return &TokenPair{AccessToken: access, RefreshToken: rawToken}, nil
}

// authorizeTarget 加载目标用户，并判断 actor 是否有权操作它。
// 权限规则：本人，或 actor 的角色是 admin。
func (s *service) authorizeTarget(ctx context.Context, actorID, targetID int64) (*User, error) {
	target, err := s.repo.FindByID(ctx, targetID)
	if err != nil {
		return nil, err
	}
	if actorID == targetID {
		return target, nil
	}

	actor, err := s.repo.FindByID(ctx, actorID)
	if err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return nil, ErrPermissionDenied
		}
		return nil, err
	}
	if actor.Role != RoleAdmin {
		return nil, ErrPermissionDenied
	}
	return target, nil
}

// ---- 查询参数解析 ----

// resolveSortField 把 API 的 sort 参数映射成数据库列。
// 空字符串默认 id；白名单之外的值返回 ErrInvalidSort。
func resolveSortField(raw string) (string, error) {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return "id", nil
	}
	column, ok := orderableFields[raw]
	if !ok {
		return "", ErrInvalidSort
	}
	return column, nil
}

// sortValueOf 取出当前排序字段的值，用于构造下一页的锚点。
func sortValueOf(u *User, orderField string) string {
	switch orderField {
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

// formatDBTime 把时间格式化成 MySQL 能直接比较的字符串（UTC）。
func formatDBTime(t time.Time) string {
	return t.UTC().Format("2006-01-02 15:04:05.999999")
}

// pageTokenPayload 是 opaque page_token 的明文结构，编码前会做 base64。
type pageTokenPayload struct {
	ID    int64  `json:"id"`
	Sort  string `json:"sort,omitempty"`
	Order string `json:"order"`
	Desc  bool   `json:"desc,omitempty"`
}

func encodePageToken(cursor *Cursor) string {
	data, err := json.Marshal(pageTokenPayload{
		ID:    cursor.ID,
		Sort:  cursor.SortValue,
		Order: cursor.OrderField,
		Desc:  cursor.OrderDesc,
	})
	if err != nil {
		// Cursor 只包含 int64/string/bool，json.Marshal 不会失败。
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodePageToken(token string) (*Cursor, error) {
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil, ErrInvalidPageToken
	}
	var payload pageTokenPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, ErrInvalidPageToken
	}
	if payload.ID <= 0 || payload.Order == "" {
		return nil, ErrInvalidPageToken
	}
	return &Cursor{
		ID:         payload.ID,
		SortValue:  payload.Sort,
		OrderField: payload.Order,
		OrderDesc:  payload.Desc,
	}, nil
}

// ---- 令牌与密码工具函数 ----

// newOpaqueToken 生成 32 字节随机 token，返回原始值与 SHA-256 哈希。
// 原始值只给客户端，数据库只保存哈希。
func newOpaqueToken() (rawToken, tokenHash string, err error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", err
	}
	rawToken = base64.RawURLEncoding.EncodeToString(buf)
	return rawToken, hashToken(rawToken), nil
}

func hashToken(rawToken string) string {
	sum := sha256.Sum256([]byte(rawToken))
	return hex.EncodeToString(sum[:])
}

// hashPassword 使用 bcrypt 生成密码哈希。
// 注意 bcrypt 的两个事实（因此 proto 契约层限制了 max_len: 72）：
//  1. bcrypt 只使用输入的前 72 字节，更长的部分会被静默截断；
//  2. 超过 72 字节时 x/crypto/bcrypt 会直接返回 ErrPasswordTooLong。
func hashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(hash), nil
}

// passwordMatches 用常数时间比较校验密码与哈希。
func passwordMatches(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}
