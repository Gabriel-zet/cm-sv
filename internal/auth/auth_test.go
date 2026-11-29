package auth

import (
	"net/http"
	"net/http/httptest"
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
	reqHTTPS.Header.Set("X-Forwarded-Proto", "https")
	m.SetCookieForRequest(rrHTTPS, reqHTTPS, "tok2")
	cookiesHTTPS := rrHTTPS.Result().Cookies()
	if len(cookiesHTTPS) != 1 || !cookiesHTTPS[0].Secure {
		t.Fatalf("expected Secure cookie when X-Forwarded-Proto=https, got %+v", cookiesHTTPS)
	}
}
