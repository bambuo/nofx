package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"nofx/auth"
	"nofx/store"

	"github.com/gin-gonic/gin"
)

const userTestJWTSecret = "user-handler-test-secret-0123456789abcdef"

func newUserTestServer(t *testing.T) (*Server, *store.Store, *gin.Engine) {
	t.Helper()
	st, err := store.New(filepath.Join(t.TempDir(), "users.db"))
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	origSecret := auth.JWTSecret
	auth.SetJWTSecret(userTestJWTSecret)
	t.Cleanup(func() { auth.SetJWTSecret(string(origSecret)) })

	s := &Server{store: st}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/api/register", s.handleRegister)
	r.POST("/api/login", s.handleLogin)
	r.POST("/api/logout", s.handleLogout)
	r.PUT("/api/user/password", func(c *gin.Context) {
		// 模拟认证中间件注入 user_id
		if uid := c.GetHeader("X-Test-User"); uid != "" {
			c.Set("user_id", uid)
		}
		s.handleChangePassword(c)
	})
	return s, st, r
}

func doJSONRequest(r *gin.Engine, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("解析响应失败：%v（%s）", err, w.Body.String())
	}
	return m
}

func TestRegisterOnlyFirstUser(t *testing.T) {
	_, st, r := newUserTestServer(t)

	// 首次注册成功并返回可用令牌
	w := doJSONRequest(r, http.MethodPost, "/api/register", map[string]any{
		"email": "owner@example.com", "password": "password123", "lang": "zh",
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("首次注册应成功，实际 %d：%s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	token, _ := body["token"].(string)
	userID, _ := body["user_id"].(string)
	if token == "" || userID == "" {
		t.Fatalf("注册响应缺少 token/user_id：%v", body)
	}
	claims, err := auth.ValidateJWT(token)
	if err != nil || claims.UserID != userID || claims.Email != "owner@example.com" {
		t.Fatalf("注册返回的令牌无效：claims=%+v err=%v", claims, err)
	}
	if _, err := st.User().GetByEmail("owner@example.com"); err != nil {
		t.Fatalf("注册后应存在用户：%v", err)
	}
	strategies, err := st.Strategy().List(userID)
	if err != nil || len(strategies) == 0 {
		t.Fatalf("注册后应创建默认策略：len=%d err=%v", len(strategies), err)
	}

	// 已有用户后注册永久关闭
	w = doJSONRequest(r, http.MethodPost, "/api/register", map[string]any{
		"email": "second@example.com", "password": "password123",
	}, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("系统初始化后注册应 403，实际 %d", w.Code)
	}
	if msg, _ := decodeBody(t, w)["error"].(string); msg != "System already initialized" {
		t.Fatalf("错误消息错误：%q", msg)
	}
}

func TestRegisterValidation(t *testing.T) {
	_, _, r := newUserTestServer(t)
	for _, body := range []map[string]any{
		{"email": "not-an-email", "password": "password123"},
		{"email": "owner@example.com", "password": "short"},
		{"email": "owner@example.com"},
	} {
		w := doJSONRequest(r, http.MethodPost, "/api/register", body, nil)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法注册参数应 400，实际 %d（body=%v）", w.Code, body)
		}
	}
}

func TestLoginFlow(t *testing.T) {
	_, st, r := newUserTestServer(t)
	hash, err := auth.HashPassword("correct-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.User().Create(&store.User{ID: "u-1", Email: "owner@example.com", PasswordHash: hash}); err != nil {
		t.Fatal(err)
	}

	// 错误密码与未知邮箱返回同一错误信息（防用户枚举）
	w := doJSONRequest(r, http.MethodPost, "/api/login", map[string]any{
		"email": "owner@example.com", "password": "wrong-password",
	}, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("错误密码应 401，实际 %d", w.Code)
	}
	if msg, _ := decodeBody(t, w)["error"].(string); msg != "Email or password incorrect" {
		t.Fatalf("错误消息错误：%q", msg)
	}

	w = doJSONRequest(r, http.MethodPost, "/api/login", map[string]any{
		"email": "nobody@example.com", "password": "wrong-password",
	}, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未知邮箱应 401，实际 %d", w.Code)
	}
	if msg, _ := decodeBody(t, w)["error"].(string); msg != "Email or password incorrect" {
		t.Fatalf("未知邮箱消息应一致（防枚举）：%q", msg)
	}

	// 正确凭据签发令牌
	w = doJSONRequest(r, http.MethodPost, "/api/login", map[string]any{
		"email": "owner@example.com", "password": "correct-password",
	}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("正确登录应 200，实际 %d：%s", w.Code, w.Body.String())
	}
	body := decodeBody(t, w)
	token, _ := body["token"].(string)
	claims, err := auth.ValidateJWT(token)
	if err != nil || claims.UserID != "u-1" || claims.Email != "owner@example.com" {
		t.Fatalf("登录令牌无效：claims=%+v err=%v", claims, err)
	}

	// 非法请求体
	w = doJSONRequest(r, http.MethodPost, "/api/login", map[string]any{"email": "bad"}, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法登录请求应 400，实际 %d", w.Code)
	}
}

func TestLogoutBlacklistsToken(t *testing.T) {
	_, _, r := newUserTestServer(t)
	token, err := auth.GenerateJWT("u-1", "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}

	// 缺少认证头
	w := doJSONRequest(r, http.MethodPost, "/api/logout", nil, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("缺少认证头应 401，实际 %d", w.Code)
	}
	// 格式错误
	w = doJSONRequest(r, http.MethodPost, "/api/logout", nil, map[string]string{"Authorization": "Token abc"})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("认证头格式错误应 401，实际 %d", w.Code)
	}
	// 无效令牌
	w = doJSONRequest(r, http.MethodPost, "/api/logout", nil, map[string]string{"Authorization": "Bearer not-a-jwt"})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("无效令牌应 401，实际 %d", w.Code)
	}

	// 正常登出：令牌进入黑名单
	w = doJSONRequest(r, http.MethodPost, "/api/logout", nil, map[string]string{"Authorization": "Bearer " + token})
	if w.Code != http.StatusOK {
		t.Fatalf("登出应 200，实际 %d", w.Code)
	}
	if !auth.IsTokenBlacklisted(token) {
		t.Fatal("登出后令牌应被列入黑名单")
	}
	if _, err := auth.ValidateJWT(token); err != nil {
		// 说明：JWT 本身仍在有效期内，黑名单由中间件校验；这里只确保登出没破坏令牌解析
		t.Fatalf("登出不应影响令牌本身的可解析性：%v", err)
	}
}

func TestChangePassword(t *testing.T) {
	_, st, r := newUserTestServer(t)
	hash, err := auth.HashPassword("old-password-123")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.User().Create(&store.User{ID: "u-2", Email: "owner@example.com", PasswordHash: hash}); err != nil {
		t.Fatal(err)
	}

	// 过短/缺失密码被拒绝
	for _, body := range []map[string]any{{"new_password": "short"}, {}} {
		w := doJSONRequest(r, http.MethodPut, "/api/user/password", body, map[string]string{"X-Test-User": "u-2"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("非法新密码应 400，实际 %d（body=%v）", w.Code, body)
		}
	}

	// 合法修改
	w := doJSONRequest(r, http.MethodPut, "/api/user/password", map[string]any{
		"new_password": "new-password-456",
	}, map[string]string{"X-Test-User": "u-2"})
	if w.Code != http.StatusOK {
		t.Fatalf("修改密码应 200，实际 %d：%s", w.Code, w.Body.String())
	}
	u, err := st.User().GetByEmail("owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !auth.CheckPassword("new-password-456", u.PasswordHash) {
		t.Fatal("新密码应校验通过")
	}
	if auth.CheckPassword("old-password-123", u.PasswordHash) {
		t.Fatal("旧密码不应再校验通过")
	}
}
