package user

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"go-api-template/internal/platform/jwt"
)

// newTestRouter 为 Handler 测试构建一个最小 Gin 引擎。
// 路由和 app.NewRouter 保持一致；之所以不复用 app.NewRouter，
// 是因为本测试在 user 包内，直接 import internal/app 会形成 import cycle。
//
// 这里使用真实的 jwt.Manager，保证注册返回的 access token 能被 JWTAuth 解析。
func newTestRouter(t *testing.T) (*gin.Engine, *testEnv) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	repo := newFakeRepository()
	refresh := newFakeRefreshTokenRepository()
	reset := newFakePasswordResetRepository()
	mail := &fakeMailSender{}
	jwtManager := jwt.New("test-secret", time.Hour, "test")
	svc := NewService(repo, refresh, reset, jwtManager, mail, time.Hour)

	h, err := NewHandler(svc)
	if err != nil {
		t.Fatalf("初始化 Handler 失败: %v", err)
	}

	r := gin.New()
	r.POST("/api/v1/users", h.CreateUser)
	r.POST("/api/v1/auth/register", h.Register)
	r.POST("/api/v1/auth/login", h.Login)
	r.POST("/api/v1/auth/refresh", h.Refresh)
	r.POST("/api/v1/auth/logout", h.Logout)
	r.POST("/api/v1/auth/request-password-reset", h.RequestPasswordReset)
	r.POST("/api/v1/auth/reset-password", h.ResetPassword)

	auth := JWTAuth(jwtManager)
	protected := r.Group("/api/v1")
	protected.Use(auth)
	{
		protected.GET("/users", h.ListUsers)
		protected.GET("/users/:id", h.GetUser)
		protected.PATCH("/users/:id", h.UpdateUser)
		protected.DELETE("/users/:id", h.DeleteUser)
		protected.POST("/users/:id/password", h.ChangePassword)
	}

	return r, &testEnv{svc: svc, repo: repo, refresh: refresh, reset: reset, mail: mail}
}

// doJSON 发起一次测试请求并返回响应记录器。
func doJSON(r *gin.Engine, method, path, bearerToken, body string) *httptest.ResponseRecorder {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	if bearerToken != "" {
		req.Header.Set("Authorization", "Bearer "+bearerToken)
	}
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// errorBody 用于断言统一错误响应结构。
type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func TestHandlerCreateUser(t *testing.T) {
	r, _ := newTestRouter(t)

	w := doJSON(r, http.MethodPost, "/api/v1/users", "",
		`{"email":"alice@example.com","password":"password123","displayName":"Alice"}`)

	if w.Code != http.StatusCreated {
		t.Fatalf("状态码应为 201，实际 %d，body=%s", w.Code, w.Body.String())
	}

	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if resp["name"] != "users/1" {
		t.Fatalf("name 应为 users/1，实际 %v", resp["name"])
	}
	if resp["email"] != "alice@example.com" {
		t.Fatalf("email 应为 alice@example.com，实际 %v", resp["email"])
	}
	if resp["role"] != RoleUser {
		t.Fatalf("新用户 role 应为 %q，实际 %v", RoleUser, resp["role"])
	}
}

func TestHandlerCreateUserValidationFailed(t *testing.T) {
	r, _ := newTestRouter(t)

	// 邮箱格式非法，protovalidate 应在 Handler 层拦截，返回 400。
	w := doJSON(r, http.MethodPost, "/api/v1/users", "",
		`{"email":"not-an-email","password":"password123","displayName":"Alice"}`)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("状态码应为 400，实际 %d，body=%s", w.Code, w.Body.String())
	}
	var eb errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &eb); err != nil {
		t.Fatalf("错误响应不是合法 JSON: %v", err)
	}
	if eb.Error.Code != "INVALID_ARGUMENT" {
		t.Fatalf("错误码应为 INVALID_ARGUMENT，实际 %q", eb.Error.Code)
	}
}

func TestHandlerAuthMiddleware(t *testing.T) {
	r, env := newTestRouter(t)

	if err := env.repo.Create(context.Background(), &User{
		Email: "alice@example.com", PasswordHash: "fake-hash", DisplayName: "Alice",
	}); err != nil {
		t.Fatalf("准备数据失败: %v", err)
	}

	// 不带 token：401。
	w := doJSON(r, http.MethodGet, "/api/v1/users/1", "", "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("无 token 状态码应为 401，实际 %d", w.Code)
	}

	// 带合法 token：200。
	jm := jwt.New("test-secret", time.Hour, "test")
	token, err := jm.Issue(1)
	if err != nil {
		t.Fatalf("签发测试 token 失败: %v", err)
	}
	w = doJSON(r, http.MethodGet, "/api/v1/users/1", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("带合法 token 状态码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}

	// 带垃圾 token：401。
	w = doJSON(r, http.MethodGet, "/api/v1/users/1", "garbage-token", "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("垃圾 token 状态码应为 401，实际 %d", w.Code)
	}
}

func TestHandlerGetUserNotFound(t *testing.T) {
	r, _ := newTestRouter(t)

	jm := jwt.New("test-secret", time.Hour, "test")
	token, _ := jm.Issue(42)

	w := doJSON(r, http.MethodGet, "/api/v1/users/999", token, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("状态码应为 404，实际 %d，body=%s", w.Code, w.Body.String())
	}
	var eb errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &eb); err != nil {
		t.Fatalf("错误响应不是合法 JSON: %v", err)
	}
	if eb.Error.Code != "NOT_FOUND" {
		t.Fatalf("错误码应为 NOT_FOUND，实际 %q", eb.Error.Code)
	}
}

func TestHandlerLogin(t *testing.T) {
	r, _ := newTestRouter(t)

	// 先注册一个真实用户（走完整 Handler 流程，密码是真实 bcrypt 哈希）。
	w := doJSON(r, http.MethodPost, "/api/v1/auth/register", "",
		`{"email":"bob@example.com","password":"password123","displayName":"Bob"}`)
	// Register 属于 /auth 的凭据颁发类端点，成功返回 200（与 /auth/login 一致），不是 201。
	if w.Code != http.StatusOK {
		t.Fatalf("注册状态码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}

	w = doJSON(r, http.MethodPost, "/api/v1/auth/login", "",
		`{"email":"bob@example.com","password":"wrong-password"}`)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("密码错误状态码应为 401，实际 %d", w.Code)
	}

	w = doJSON(r, http.MethodPost, "/api/v1/auth/login", "",
		`{"email":"bob@example.com","password":"password123"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("登录成功状态码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if resp["accessToken"] == "" {
		t.Fatalf("响应应包含 accessToken，实际 %v", resp)
	}
	if resp["refreshToken"] == "" {
		t.Fatalf("响应应包含 refreshToken，实际 %v", resp)
	}
}

func TestHandlerListUsersPagination(t *testing.T) {
	r, env := newTestRouter(t)

	for i := 1; i <= 3; i++ {
		if err := env.repo.Create(context.Background(), &User{
			Email:        fmt.Sprintf("u%d@example.com", i),
			PasswordHash: "fake-hash",
			DisplayName:  fmt.Sprintf("U%d", i),
		}); err != nil {
			t.Fatalf("准备数据失败: %v", err)
		}
	}

	jm := jwt.New("test-secret", time.Hour, "test")
	token, _ := jm.Issue(1)

	w := doJSON(r, http.MethodGet, "/api/v1/users?pageSize=2", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("状态码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	users := resp["users"].([]any)
	if len(users) != 2 {
		t.Fatalf("应返回 2 条，实际 %d", len(users))
	}
	next, _ := resp["nextPageToken"].(string)
	if next == "" {
		t.Fatal("应有 nextPageToken")
	}
	if next == "2" {
		t.Fatal("nextPageToken 必须是不透明令牌，不能是明文 offset")
	}

	// 跟进下一页，应返回最后 1 条且没有 nextPageToken。
	w = doJSON(r, http.MethodGet, "/api/v1/users?pageSize=2&pageToken="+url.QueryEscape(next), token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("第二页状态码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("第二页响应不是合法 JSON: %v", err)
	}
	users = resp["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("第二页应返回 1 条，实际 %d", len(users))
	}
	if resp["nextPageToken"] != "" {
		t.Fatalf("最后一页不应有 nextPageToken，实际 %v", resp["nextPageToken"])
	}
}

func TestHandlerListUsersFilterAndOrder(t *testing.T) {
	r, env := newTestRouter(t)

	for _, name := range []string{"Bravo", "Alpha", "Charlie"} {
		if err := env.repo.Create(context.Background(), &User{
			Email:        strings.ToLower(name) + "@example.com",
			PasswordHash: "fake-hash",
			DisplayName:  name,
		}); err != nil {
			t.Fatalf("准备数据失败: %v", err)
		}
	}

	jm := jwt.New("test-secret", time.Hour, "test")
	token, _ := jm.Issue(1)

	w := doJSON(r, http.MethodGet, "/api/v1/users?displayName=Bravo", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("过滤查询状态码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	users := resp["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("过滤后应剩 1 条，实际 %d", len(users))
	}

	// 两个过滤参数同时传时按 AND 组合。
	w = doJSON(r, http.MethodGet, "/api/v1/users?email=alpha%40example.com&displayName=Alpha", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("AND 过滤状态码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	users = resp["users"].([]any)
	if len(users) != 1 {
		t.Fatalf("AND 过滤后应剩 1 条，实际 %d", len(users))
	}

	w = doJSON(r, http.MethodGet, "/api/v1/users?sort=email&desc=true", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("排序查询状态码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	users = resp["users"].([]any)
	first := users[0].(map[string]any)
	if first["email"] != "charlie@example.com" {
		t.Fatalf("email desc 第一条应是 charlie，实际 %v", first["email"])
	}

	// 非法 sort、非法 desc 值、非法 email 格式都应返回 400。
	if w := doJSON(r, http.MethodGet, "/api/v1/users?sort=password", token, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 sort 应为 400，实际 %d", w.Code)
	}
	if w := doJSON(r, http.MethodGet, "/api/v1/users?desc=maybe", token, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 desc 应为 400，实际 %d", w.Code)
	}
	if w := doJSON(r, http.MethodGet, "/api/v1/users?email=not-an-email", token, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 email 格式应为 400，实际 %d", w.Code)
	}
}

// ---- 资源属主 / 管理员授权 ----

type authTokens struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
}

// registerTokensForTest 走完整注册流程创建一个真实用户（含 bcrypt 哈希），返回双 token。
// fakeRepository 的 ID 从 1 开始自增，所以按注册顺序依次是 users/1、users/2……
func registerTokensForTest(t *testing.T, r *gin.Engine, email, password, displayName string) authTokens {
	t.Helper()

	w := doJSON(r, http.MethodPost, "/api/v1/auth/register", "",
		fmt.Sprintf(`{"email":%q,"password":%q,"displayName":%q}`, email, password, displayName))
	if w.Code != http.StatusOK {
		t.Fatalf("注册 %s 失败：状态码 %d，body=%s", email, w.Code, w.Body.String())
	}
	var tokens authTokens
	if err := json.Unmarshal(w.Body.Bytes(), &tokens); err != nil {
		t.Fatalf("注册响应不是合法 JSON: %v", err)
	}
	if tokens.AccessToken == "" || tokens.RefreshToken == "" {
		t.Fatal("注册响应缺少 access/refresh token")
	}
	return tokens
}

func registerForTest(t *testing.T, r *gin.Engine, email, password, displayName string) string {
	t.Helper()
	return registerTokensForTest(t, r, email, password, displayName).AccessToken
}

// TestHandlerOwnershipAllowSelf 验证属主本人可以操作自己的资源：
// 改昵称、改密码、删账号都应成功。
func TestHandlerOwnershipAllowSelf(t *testing.T) {
	r, env := newTestRouter(t)
	token := registerForTest(t, r, "owner@example.com", "password123", "Owner") // users/1

	// 1. 改自己的昵称。
	w := doJSON(r, http.MethodPatch, "/api/v1/users/1", token, `{"displayName":"OwnerRenamed"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("改自己昵称应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if u, err := env.repo.FindByID(context.Background(), 1); err != nil || u.DisplayName != "OwnerRenamed" {
		t.Fatalf("昵称应已更新为 OwnerRenamed，实际 %+v，err=%v", u, err)
	}

	// 2. 改自己的密码。
	w = doJSON(r, http.MethodPost, "/api/v1/users/1/password", token,
		`{"currentPassword":"password123","newPassword":"newpassword456"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("改自己密码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if u, err := env.repo.FindByID(context.Background(), 1); err != nil || !passwordMatches(u.PasswordHash, "newpassword456") {
		t.Fatalf("新密码应已生效，err=%v", err)
	}

	// 3. 删自己。
	w = doJSON(r, http.MethodDelete, "/api/v1/users/1", token, "")
	if w.Code != http.StatusOK {
		t.Fatalf("删自己应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if _, err := env.repo.FindByID(context.Background(), 1); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("用户 1 应已被删除，实际 err=%v", err)
	}
}

// TestHandlerOwnershipDenyOthers 验证普通用户无法操作其他用户：
// 三个写接口都返回 403 + PERMISSION_DENIED，且用户 2 的数据没有任何变化。
func TestHandlerOwnershipDenyOthers(t *testing.T) {
	cases := []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"PATCH 他人昵称", http.MethodPatch, "/api/v1/users/2", `{"displayName":"Hacked"}`},
		{"DELETE 他人账号", http.MethodDelete, "/api/v1/users/2", ""},
		{
			"改他人密码", http.MethodPost, "/api/v1/users/2/password",
			`{"currentPassword":"password123","newPassword":"hacked123456"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, env := newTestRouter(t)
			token1 := registerForTest(t, r, "owner@example.com", "password123", "Owner") // users/1
			registerForTest(t, r, "other@example.com", "password123", "Other")           // users/2

			w := doJSON(r, tc.method, tc.path, token1, tc.body)
			if w.Code != http.StatusForbidden {
				t.Fatalf("越权应返回 403，实际 %d，body=%s", w.Code, w.Body.String())
			}

			var eb errorBody
			if err := json.Unmarshal(w.Body.Bytes(), &eb); err != nil {
				t.Fatalf("错误响应不是合法 JSON: %v", err)
			}
			if eb.Error.Code != "PERMISSION_DENIED" {
				t.Fatalf("错误码应为 PERMISSION_DENIED，实际 %q", eb.Error.Code)
			}

			// 越权请求不能落库：用户 2 仍存在，昵称与密码都未变。
			other, err := env.repo.FindByID(context.Background(), 2)
			if err != nil {
				t.Fatalf("用户 2 不应被删除: %v", err)
			}
			if other.DisplayName != "Other" {
				t.Fatalf("用户 2 昵称不应被修改，实际 %q", other.DisplayName)
			}
			if !passwordMatches(other.PasswordHash, "password123") {
				t.Fatal("用户 2 的密码不应被修改")
			}
		})
	}
}

// TestHandlerAdminCanOperateOthers 验证 admin 可以修改和删除其他用户，
// 但仍然不能绕过 current_password 修改别人的密码。
func TestHandlerAdminCanOperateOthers(t *testing.T) {
	r, env := newTestRouter(t)
	adminToken := registerForTest(t, r, "admin@example.com", "password123", "Admin") // users/1
	registerForTest(t, r, "member@example.com", "password123", "Member")             // users/2

	// 直接把用户 1 提升为管理员（真实环境由运维执行 UPDATE）。
	env.repo.users[1].Role = RoleAdmin

	w := doJSON(r, http.MethodPatch, "/api/v1/users/2", adminToken, `{"displayName":"RenamedByAdmin"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("管理员改他人昵称应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if u, _ := env.repo.FindByID(context.Background(), 2); u.DisplayName != "RenamedByAdmin" {
		t.Fatalf("管理员修改应生效，实际 %q", u.DisplayName)
	}

	w = doJSON(r, http.MethodPost, "/api/v1/users/2/password", adminToken,
		`{"currentPassword":"password123","newPassword":"newpassword456"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("管理员改他人密码应为 403，实际 %d，body=%s", w.Code, w.Body.String())
	}

	w = doJSON(r, http.MethodDelete, "/api/v1/users/2", adminToken, "")
	if w.Code != http.StatusOK {
		t.Fatalf("管理员删他人应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if _, err := env.repo.FindByID(context.Background(), 2); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("用户 2 应已被删除，实际 err=%v", err)
	}
}

// TestHandlerOwnershipMissingUserID 验证 Context 里没有 userID 时返回 500 而不是 403：
// 那是路由或中间件装配错误（服务端问题），不是调用方权限不足。
func TestHandlerOwnershipMissingUserID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	env := newTestEnv()
	h, err := NewHandler(env.svc)
	if err != nil {
		t.Fatalf("初始化 Handler 失败: %v", err)
	}

	// 故意不挂 JWTAuth：Context 里永远不会出现 userID。
	r := gin.New()
	r.PATCH("/api/v1/users/:id", h.UpdateUser)

	w := doJSON(r, http.MethodPatch, "/api/v1/users/1", "", `{"displayName":"Nobody"}`)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("缺少 userID 应返回 500，实际 %d，body=%s", w.Code, w.Body.String())
	}

	var eb errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &eb); err != nil {
		t.Fatalf("错误响应不是合法 JSON: %v", err)
	}
	if eb.Error.Code != "INTERNAL" {
		t.Fatalf("错误码应为 INTERNAL，实际 %q", eb.Error.Code)
	}
}

// TestHandlerProtectedRouteStillRequiresAuth 锁定“认证与授权不混”：
// 无 token 访问三个受保护写接口，仍必须是 401，而不是被授权逻辑误报为 403。
func TestHandlerProtectedRouteStillRequiresAuth(t *testing.T) {
	r, _ := newTestRouter(t)

	requests := []struct {
		method, path, body string
	}{
		{http.MethodPatch, "/api/v1/users/1", `{"displayName":"X"}`},
		{http.MethodDelete, "/api/v1/users/1", ""},
		{http.MethodPost, "/api/v1/users/1/password", `{"currentPassword":"x","newPassword":"newpassword456"}`},
	}
	for _, req := range requests {
		w := doJSON(r, req.method, req.path, "", req.body)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s 无 token 应为 401，实际 %d，body=%s", req.method, req.path, w.Code, w.Body.String())
		}
	}
}

// TestHandlerAuthFailureStopsHandlerChain 锁定“认证失败必须中止调用链”：
// JWTAuth 里只 return 不 Abort 的话，gin 仍会继续执行 Handler，
// 结果是 401 状态码 + 两段 JSON 拼接的畸形响应，且 Handler 可能继续落库。
func TestHandlerAuthFailureStopsHandlerChain(t *testing.T) {
	r, env := newTestRouter(t)

	if err := env.repo.Create(context.Background(), &User{
		Email: "victim@example.com", PasswordHash: "fake-hash", DisplayName: "Victim",
	}); err != nil {
		t.Fatalf("准备数据失败: %v", err)
	}

	cases := []struct {
		name   string
		token  string
		method string
		path   string
		body   string
	}{
		{"无 token 改他人", "", http.MethodPatch, "/api/v1/users/1", `{"displayName":"Hacked"}`},
		{"垃圾 token 删他人", "garbage-token", http.MethodDelete, "/api/v1/users/1", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := doJSON(r, tc.method, tc.path, tc.token, tc.body)
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("应为 401，实际 %d，body=%s", w.Code, w.Body.String())
			}

			// 响应体必须是单个完整 JSON。若中间件没 Abort，Handler 会再写一段 body，
			// json.Unmarshal 会因 "invalid character '{' after top-level value" 失败。
			var eb errorBody
			if err := json.Unmarshal(w.Body.Bytes(), &eb); err != nil {
				t.Fatalf("401 响应体必须是单个合法 JSON（可能 Handler 未被中止），实际 %v，body=%s", err, w.Body.String())
			}
			if eb.Error.Code != "UNAUTHENTICATED" {
				t.Fatalf("错误码应为 UNAUTHENTICATED，实际 %q", eb.Error.Code)
			}

			// 认证失败不能产生任何副作用。
			u, err := env.repo.FindByID(context.Background(), 1)
			if err != nil {
				t.Fatalf("用户不应被删除: %v", err)
			}
			if u.DisplayName != "Victim" {
				t.Fatalf("用户昵称不应被修改，实际 %q", u.DisplayName)
			}
		})
	}
}

// ---- Refresh Token / Password Reset ----

func TestHandlerRefreshTokenRotation(t *testing.T) {
	r, _ := newTestRouter(t)
	tokens := registerTokensForTest(t, r, "refresh@example.com", "password123", "Refresh")

	w := doJSON(r, http.MethodPost, "/api/v1/auth/refresh", "",
		fmt.Sprintf(`{"refreshToken":%q}`, tokens.RefreshToken))
	if w.Code != http.StatusOK {
		t.Fatalf("刷新应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	var next authTokens
	if err := json.Unmarshal(w.Body.Bytes(), &next); err != nil {
		t.Fatalf("刷新响应不是合法 JSON: %v", err)
	}
	if next.AccessToken == "" || next.RefreshToken == "" || next.RefreshToken == tokens.RefreshToken {
		t.Fatalf("刷新应返回全新的双 token，实际 %+v", next)
	}

	// 旧 refresh token 已被轮换，再次使用应 401。
	w = doJSON(r, http.MethodPost, "/api/v1/auth/refresh", "",
		fmt.Sprintf(`{"refreshToken":%q}`, tokens.RefreshToken))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("旧 refresh token 应返回 401，实际 %d，body=%s", w.Code, w.Body.String())
	}
	var eb errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &eb); err != nil {
		t.Fatalf("错误响应不是合法 JSON: %v", err)
	}
	if eb.Error.Code != "UNAUTHENTICATED" {
		t.Fatalf("错误码应为 UNAUTHENTICATED，实际 %q", eb.Error.Code)
	}

	// 新 refresh token 仍可用。
	w = doJSON(r, http.MethodPost, "/api/v1/auth/refresh", "",
		fmt.Sprintf(`{"refreshToken":%q}`, next.RefreshToken))
	if w.Code != http.StatusOK {
		t.Fatalf("新 refresh token 应可用，实际 %d，body=%s", w.Code, w.Body.String())
	}
}

func TestHandlerLogout(t *testing.T) {
	r, _ := newTestRouter(t)
	tokens := registerTokensForTest(t, r, "logout@example.com", "password123", "Logout")

	w := doJSON(r, http.MethodPost, "/api/v1/auth/logout", "",
		fmt.Sprintf(`{"refreshToken":%q}`, tokens.RefreshToken))
	if w.Code != http.StatusOK {
		t.Fatalf("退出登录应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}

	// 退出后旧 refresh token 不能再刷新。
	w = doJSON(r, http.MethodPost, "/api/v1/auth/refresh", "",
		fmt.Sprintf(`{"refreshToken":%q}`, tokens.RefreshToken))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("退出后刷新应为 401，实际 %d，body=%s", w.Code, w.Body.String())
	}

	// 重复退出应当幂等成功。
	w = doJSON(r, http.MethodPost, "/api/v1/auth/logout", "",
		fmt.Sprintf(`{"refreshToken":%q}`, tokens.RefreshToken))
	if w.Code != http.StatusOK {
		t.Fatalf("重复退出应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
}

func TestHandlerPasswordReset(t *testing.T) {
	r, env := newTestRouter(t)
	registerForTest(t, r, "reset@example.com", "old-password", "Reset")

	// 未知邮箱也返回 200，且不发送邮件。
	w := doJSON(r, http.MethodPost, "/api/v1/auth/request-password-reset", "",
		`{"email":"nobody@example.com"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("未知邮箱请求重置应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if env.mail.token != "" {
		t.Fatal("未知邮箱不应发送邮件")
	}

	w = doJSON(r, http.MethodPost, "/api/v1/auth/request-password-reset", "",
		`{"email":"reset@example.com"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("请求重置应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}
	if env.mail.token == "" {
		t.Fatal("应发送带 token 的重置邮件")
	}

	w = doJSON(r, http.MethodPost, "/api/v1/auth/reset-password", "",
		fmt.Sprintf(`{"token":%q,"newPassword":"new-password"}`, env.mail.token))
	if w.Code != http.StatusOK {
		t.Fatalf("重置密码应为 200，实际 %d，body=%s", w.Code, w.Body.String())
	}

	w = doJSON(r, http.MethodPost, "/api/v1/auth/login", "",
		`{"email":"reset@example.com","password":"old-password"}`)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("旧密码登录应 401，实际 %d", w.Code)
	}
	w = doJSON(r, http.MethodPost, "/api/v1/auth/login", "",
		`{"email":"reset@example.com","password":"new-password"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("新密码登录应 200，实际 %d，body=%s", w.Code, w.Body.String())
	}

	// 令牌一次性：再次使用返回 400。
	w = doJSON(r, http.MethodPost, "/api/v1/auth/reset-password", "",
		fmt.Sprintf(`{"token":%q,"newPassword":"another-password"}`, env.mail.token))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("重复使用重置令牌应为 400，实际 %d，body=%s", w.Code, w.Body.String())
	}
	var eb errorBody
	if err := json.Unmarshal(w.Body.Bytes(), &eb); err != nil {
		t.Fatalf("错误响应不是合法 JSON: %v", err)
	}
	if eb.Error.Code != "INVALID_ARGUMENT" {
		t.Fatalf("错误码应为 INVALID_ARGUMENT，实际 %q", eb.Error.Code)
	}
}
