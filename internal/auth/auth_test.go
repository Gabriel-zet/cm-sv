package auth

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHashAndVerifyPassword(t *testing.T) {
	hash, err := HashPassword("super_secret_123")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !VerifyPassword("super_secret_123", hash) {
		t.Fatalf("VerifyPassword rejected valid password")
	}
	if VerifyPassword("wrong_password", hash) {
		t.Fatalf("VerifyPassword accepted wrong password")
	}
}

func TestVerifyPasswordRejectsMalformedAndTruncatedHashes(t *testing.T) {
	cases := []struct {
		name    string
		encoded string
	}{
		{"truncated_empty_hash", "pbkdf2$100000$aabbccdd00112233$"},
		{"empty_salt", "pbkdf2$100000$$00112233"},
		{"zero_iterations", "pbkdf2$0$aabbccdd00112233$00"},
		{"negative_iterations", "pbkdf2$-5$aabb$cc"},
		{"empty_string", ""},
		{"invalid_format", "invalid"},
		{"non_numeric_iterations", "pbkdf2$abc$aabb$cc"},
		{"invalid_salt_hex", "pbkdf2$100000$zz$00"},
		{"invalid_hash_hex", "pbkdf2$100000$aabb$zz"},
		{"wrong_scheme", "bcrypt$100000$aabb$cc"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if VerifyPassword("qualquer", tc.encoded) {
				t.Errorf("VerifyPassword(%q, %q) returned true, expected false", "qualquer", tc.encoded)
			}
		})
	}
}

func TestSessionLifecycleAndExpiredCleanup(t *testing.T) {
	hash, err := HashPassword("secret_pass")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	m := NewManager("admin", hash)

	if _, err := m.Login("admin", "wrong"); err == nil {
		t.Fatalf("expected Login with wrong password to fail")
	}

	token, err := m.Login("admin", "secret_pass")
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if !m.Validate(token) {
		t.Fatalf("expected newly issued token to be valid")
	}

	m.Logout(token)
	if m.Validate(token) {
		t.Fatalf("expected logged out token to be invalid")
	}

	// Insert an expired session directly and verify a subsequent Login cleans it up.
	m.mu.Lock()
	m.sessions["expired"] = session{
		username:  "admin",
		expiresAt: time.Now().Add(-1 * time.Minute),
	}
	m.mu.Unlock()

	if _, err := m.Login("admin", "secret_pass"); err != nil {
		t.Fatalf("second Login failed: %v", err)
	}

	m.mu.Lock()
	_, exists := m.sessions["expired"]
	m.mu.Unlock()
	if exists {
		t.Fatalf("expected expired session to be purged from sessions map on Login")
	}
}

func TestSetCookieForRequestSetsSecureOnlyOnHTTPS(t *testing.T) {
	m := NewManager("admin", "")

	rrHTTP := httptest.NewRecorder()
	reqHTTP := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/login", nil)
	m.SetCookieForRequest(rrHTTP, reqHTTP, "tok1")
	cookiesHTTP := rrHTTP.Result().Cookies()
	if len(cookiesHTTP) != 1 || cookiesHTTP[0].Secure {
		t.Fatalf("expected non-Secure cookie on plain HTTP, got %+v", cookiesHTTP)
	}

	rrHTTPS := httptest.NewRecorder()
	reqHTTPS := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/login", nil)
	reqHTTPS.RemoteAddr = "127.0.0.1:12345"
	reqHTTPS.Header.Set("X-Forwarded-Proto", "https")
	m.SetCookieForRequest(rrHTTPS, reqHTTPS, "tok2")
	cookiesHTTPS := rrHTTPS.Result().Cookies()
	if len(cookiesHTTPS) != 1 || !cookiesHTTPS[0].Secure {
		t.Fatalf("expected Secure cookie when X-Forwarded-Proto=https from loopback proxy, got %+v", cookiesHTTPS)
	}

	rrSpoofed := httptest.NewRecorder()
	reqSpoofed := httptest.NewRequest(http.MethodPost, "http://localhost:8080/api/login", nil)
	reqSpoofed.RemoteAddr = "192.0.2.50:12345"
	reqSpoofed.Header.Set("X-Forwarded-Proto", "https")
	m.SetCookieForRequest(rrSpoofed, reqSpoofed, "tok3")
	cookiesSpoofed := rrSpoofed.Result().Cookies()
	if len(cookiesSpoofed) != 1 || cookiesSpoofed[0].Secure {
		t.Fatalf("expected non-Secure cookie when X-Forwarded-Proto=https is spoofed from non-loopback IP, got %+v", cookiesSpoofed)
	}
}

func TestIngestTokenGenerateHashAndVerify(t *testing.T) {
	token, hash, err := GenerateIngestToken()
	if err != nil {
		t.Fatalf("GenerateIngestToken failed: %v", err)
	}
	if token == "" {
		t.Fatal("expected non-empty token")
	}
	if !strings.HasPrefix(hash, "sha256$") || len(hash) != len("sha256$")+64 {
		t.Fatalf("expected sha256$<64-hex> hash, got %q", hash)
	}
	if !VerifyIngestToken(token, hash) {
		t.Errorf("VerifyIngestToken rejected valid generated token")
	}
	if VerifyIngestToken("wrong-token", hash) {
		t.Errorf("VerifyIngestToken accepted wrong token")
	}

	pbkdf2Hash, err := HashPassword("my_ingest_secret")
	if err != nil {
		t.Fatalf("HashPassword failed: %v", err)
	}
	if !VerifyIngestToken("my_ingest_secret", pbkdf2Hash) {
		t.Errorf("VerifyIngestToken rejected valid pbkdf2 secret")
	}
	if VerifyIngestToken("wrong_secret", pbkdf2Hash) {
		t.Errorf("VerifyIngestToken accepted wrong pbkdf2 secret")
	}

	invalidCases := []struct {
		token string
		hash  string
	}{
		{"", hash},
		{token, ""},
		{"plain", "plain"},
		{token, "sha256$nothex"},
		{token, "sha256$001122"},
	}
	for _, tc := range invalidCases {
		if VerifyIngestToken(tc.token, tc.hash) {
			t.Errorf("VerifyIngestToken(%q, %q) returned true, expected false", tc.token, tc.hash)
		}
	}
}

type memoryRevoker struct {
	mu      sync.Mutex
	revoked map[string]time.Time
}

func newMemoryRevoker() *memoryRevoker {
	return &memoryRevoker{revoked: make(map[string]time.Time)}
}

func (r *memoryRevoker) RevokeSession(jti string, expiresAt time.Time) error {
	r.mu.Lock()
	r.revoked[jti] = expiresAt
	r.mu.Unlock()
	return nil
}

func (r *memoryRevoker) IsSessionRevoked(jti string) (bool, error) {
	r.mu.Lock()
	exp, ok := r.revoked[jti]
	r.mu.Unlock()
	return ok && time.Now().Before(exp), nil
}

func TestSignedSessionPersistsAcrossRestartAndRevokesOnLogoutOrPasswordChange(t *testing.T) {
	hash1, err := HashPassword("secret_one")
	if err != nil {
		t.Fatalf("HashPassword 1 failed: %v", err)
	}
	hash2, err := HashPassword("secret_two")
	if err != nil {
		t.Fatalf("HashPassword 2 failed: %v", err)
	}

	secret := "persistent-session-secret-with-enough-entropy-32bytes"
	revoker := newMemoryRevoker()

	m1 := NewManagerWithConfig("admin", hash1, secret, revoker)
	token, err := m1.Login("admin", "secret_one")
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if !strings.HasPrefix(token, "v1.") {
		t.Fatalf("expected signed v1. token, got %q", token)
	}

	// Simulate systemd restart with same secret + revoker
	m2 := NewManagerWithConfig("admin", hash1, secret, revoker)
	if !m2.Validate(token) {
		t.Fatalf("expected signed token to remain valid after server restart")
	}

	// Tampered token must be rejected
	if m2.Validate(token + "tamper") {
		t.Fatalf("expected tampered token to be rejected")
	}
	parts := strings.Split(token, ".")
	if len(parts) == 3 && m2.Validate(parts[0]+"."+parts[1]+"x."+parts[2]) {
		t.Fatalf("expected payload-tampered token to be rejected")
	}

	// Password change must invalidate previously issued tokens
	mChangedPass := NewManagerWithConfig("admin", hash2, secret, revoker)
	if mChangedPass.Validate(token) {
		t.Fatalf("expected token to be invalidated after password hash change")
	}

	// Logout revokes token across restarts
	m2.Logout(token)
	if m2.Validate(token) {
		t.Fatalf("expected token to be invalid immediately after Logout")
	}
	m3 := NewManagerWithConfig("admin", hash1, secret, revoker)
	if m3.Validate(token) {
		t.Fatalf("expected logged out token to stay revoked after restart")
	}
}

func TestLoadOrCreateSessionSecret(t *testing.T) {
	secretPath := filepath.Join(t.TempDir(), ".session_secret")

	s1, err := LoadOrCreateSessionSecret(secretPath)
	if err != nil {
		t.Fatalf("LoadOrCreateSessionSecret create failed: %v", err)
	}
	if len(s1) < 32 {
		t.Fatalf("expected secret length >= 32, got %d", len(s1))
	}

	info, err := os.Stat(secretPath)
	if err != nil {
		t.Fatalf("Stat secret file failed: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Errorf("expected mode 0600 on .session_secret, got %v", info.Mode().Perm())
	}

	s2, err := LoadOrCreateSessionSecret(secretPath)
	if err != nil {
		t.Fatalf("LoadOrCreateSessionSecret reload failed: %v", err)
	}
	if s2 != s1 {
		t.Fatalf("expected persisted secret %q, got %q", s1, s2)
	}
}
