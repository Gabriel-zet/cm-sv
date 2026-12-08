package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	pbkdf2Iterations    = 100_000
	minPBKDF2Iterations = 1_000
	maxPBKDF2Iterations = 10_000_000
	saltBytes           = 16
	minSaltBytes        = 8
	derivedKeyBytes     = 32
	sessionTTL          = 24 * time.Hour
	cookieName          = "camera_session"
)

// --- Hash de senha (PBKDF2-HMAC-SHA256 implementado com a stdlib do Go) --- 

func pbkdf2(password, salt []byte, iterations, keyLen int) []byte {
	h := hmac.New(sha256.New, password)
	hashLen := h.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen

	var dk []byte
	for block := 1; block <= numBlocks; block++ {
		h.Reset()
		h.Write(salt)
		var blockIndex [4]byte
		blockIndex[0] = byte(block >> 24)
		blockIndex[1] = byte(block >> 16)
		blockIndex[2] = byte(block >> 8)
		blockIndex[3] = byte(block)
		h.Write(blockIndex[:])
		u := h.Sum(nil)

		t := make([]byte, len(u))
		copy(t, u)

		for i := 1; i < iterations; i++ {
			h.Reset()
			h.Write(u)
			u = h.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

// HashPassword gera um hash no formato "pbkdf2$iterations$salt_hex$hash_hex"
func HashPassword(password string) (string, error) {
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hash := pbkdf2([]byte(password), salt, pbkdf2Iterations, 32)
	return fmt.Sprintf("pbkdf2$%d$%s$%s", pbkdf2Iterations, hex.EncodeToString(salt), hex.EncodeToString(hash)), nil
}

// VerifyPassword compara a senha informada com o hash armazenado.
func VerifyPassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2" {
		return false
	}
	iterations, err := strconv.Atoi(parts[1])
	if err != nil || iterations < minPBKDF2Iterations || iterations > maxPBKDF2Iterations {
		return false
	}
	salt, err := hex.DecodeString(parts[2])
	if err != nil || len(salt) < minSaltBytes {
		return false
	}
	expected, err := hex.DecodeString(parts[3])
	if err != nil || len(expected) != derivedKeyBytes {
		return false
	}
	computed := pbkdf2([]byte(password), salt, iterations, len(expected))
	return subtle.ConstantTimeCompare(computed, expected) == 1
}

// --- Tokens de ingestão (câmeras push_ingest) ---

// HashIngestToken gera o hash SHA-256 prefixado ("sha256$<hex>") para tokens aleatórios de ingestão.
func HashIngestToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "sha256$" + hex.EncodeToString(sum[:])
}

// GenerateIngestToken gera um token aleatório de 32 bytes (URL-safe) e seu hash correspondente.
func GenerateIngestToken() (token string, hash string, err error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, HashIngestToken(token), nil
}

// VerifyIngestToken compara um token enviado por câmera push_ingest contra um hash "sha256$<hex>" ou "pbkdf2$...".
func VerifyIngestToken(token, encoded string) bool {
	if token == "" || encoded == "" {
		return false
	}
	if strings.HasPrefix(encoded, "pbkdf2$") {
		return VerifyPassword(token, encoded)
	}
	if !strings.HasPrefix(encoded, "sha256$") {
		return false
	}
	hexExpected := strings.TrimPrefix(encoded, "sha256$")
	expected, err := hex.DecodeString(hexExpected)
	if err != nil || len(expected) != sha256.Size {
		return false
	}
	computed := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(computed[:], expected) == 1
}

// --- Sessões ---

type session struct {
	username  string
	expiresAt time.Time
}

type Manager struct {
	username     string
	passwordHash string

	mu       sync.Mutex
	sessions map[string]session
}

func NewManager(username, passwordHash string) *Manager {
	return &Manager{
		username:     username,
		passwordHash: passwordHash,
		sessions:     make(map[string]session),
	}
}

func (m *Manager) Login(username, password string) (string, error) {
	passOK := VerifyPassword(password, m.passwordHash)
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(m.username)) == 1
	if !userOK || !passOK {
		return "", errors.New("usuário ou senha inválidos")
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	tokenStr := base64.URLEncoding.EncodeToString(token)
	now := time.Now()

	m.mu.Lock()
	for k, s := range m.sessions {
		if now.After(s.expiresAt) {
			delete(m.sessions, k)
		}
	}
	m.sessions[tokenStr] = session{username: username, expiresAt: now.Add(sessionTTL)}
	m.mu.Unlock()

	return tokenStr, nil
}

func (m *Manager) Logout(token string) {
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
}

func (m *Manager) Validate(token string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[token]
	if !ok || time.Now().After(s.expiresAt) {
		delete(m.sessions, token)
		return false
	}
	return true
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (m *Manager) SetCookie(w http.ResponseWriter, token string) {
	m.SetCookieForRequest(w, nil, token)
}

func (m *Manager) SetCookieForRequest(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteStrictMode,
		Expires:  time.Now().Add(sessionTTL),
	})
}

func (m *Manager) ClearCookie(w http.ResponseWriter) {
	m.ClearCookieForRequest(w, nil)
}

func (m *Manager) ClearCookieForRequest(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPSRequest(r),
		SameSite: http.SameSiteStrictMode,
	})
}

// Middleware protege rotas exigindo sessão válida via cookie.
func (m *Manager) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(cookieName)
		if err != nil || !m.Validate(cookie.Value) {
			http.Error(w, `{"error":"não autenticado"}`, http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
