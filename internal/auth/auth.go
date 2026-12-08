package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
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
	sessionTTL          = 7 * 24 * time.Hour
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

// SessionRevoker persiste revogações (logout) entre reinícios do servidor.
type SessionRevoker interface {
	RevokeSession(jti string, expiresAt time.Time) error
	IsSessionRevoked(jti string) (bool, error)
}

type session struct {
	username  string
	expiresAt time.Time
}

type signedSessionPayload struct {
	Username string `json:"u"`
	JTI      string `json:"jti"`
	Exp      int64  `json:"exp"`
	PassFP   string `json:"pfp"`
}

type Manager struct {
	username        string
	passwordHash    string
	sessionKey      []byte
	passFingerprint string
	revoker         SessionRevoker

	mu       sync.Mutex
	sessions map[string]session
	revoked  map[string]time.Time
}

// LoadOrCreateSessionSecret carrega o segredo persistente de assinatura de sessão ou cria um novo com permissão 0600.
func LoadOrCreateSessionSecret(path string) (string, error) {
	if data, err := os.ReadFile(path); err == nil {
		if existing := strings.TrimSpace(string(data)); len(existing) >= 32 {
			_ = os.Chmod(path, 0600)
			return existing, nil
		}
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("erro ao gerar segredo de sessão: %w", err)
	}
	secret := base64.RawURLEncoding.EncodeToString(raw)

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", fmt.Errorf("erro ao criar diretório para segredo de sessão: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".session_secret-*.tmp")
	if err != nil {
		return "", fmt.Errorf("erro ao gravar segredo de sessão: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(secret + "\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return secret, nil
}

func deriveSessionKey(secret string) []byte {
	if strings.TrimSpace(secret) == "" {
		raw := make([]byte, 32)
		_, _ = rand.Read(raw)
		return raw
	}
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func computePasswordFingerprint(passwordHash string) string {
	sum := sha256.Sum256([]byte(passwordHash))
	return hex.EncodeToString(sum[:8])
}

func NewManager(username, passwordHash string) *Manager {
	return NewManagerWithConfig(username, passwordHash, "", nil)
}

func NewManagerWithConfig(username, passwordHash, sessionSecret string, revoker SessionRevoker) *Manager {
	return &Manager{
		username:        username,
		passwordHash:    passwordHash,
		sessionKey:      deriveSessionKey(sessionSecret),
		passFingerprint: computePasswordFingerprint(passwordHash),
		revoker:         revoker,
		sessions:        make(map[string]session),
		revoked:         make(map[string]time.Time),
	}
}

func (m *Manager) signToken(username string, now time.Time) (string, error) {
	jtiRaw := make([]byte, 16)
	if _, err := rand.Read(jtiRaw); err != nil {
		return "", err
	}
	payload := signedSessionPayload{
		Username: username,
		JTI:      base64.RawURLEncoding.EncodeToString(jtiRaw),
		Exp:      now.Add(sessionTTL).Unix(),
		PassFP:   m.passFingerprint,
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	signingInput := "v1." + base64.RawURLEncoding.EncodeToString(rawJSON)
	mac := hmac.New(sha256.New, m.sessionKey)
	mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

func (m *Manager) parseSignedToken(token string) (*signedSessionPayload, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != "v1" || parts[1] == "" || parts[2] == "" {
		return nil, false
	}
	signingInput := parts[0] + "." + parts[1]
	mac := hmac.New(sha256.New, m.sessionKey)
	mac.Write([]byte(signingInput))
	expectedSig := mac.Sum(nil)

	gotSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(expectedSig, gotSig) {
		return nil, false
	}

	rawJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, false
	}
	var payload signedSessionPayload
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return nil, false
	}
	if payload.JTI == "" || payload.Exp <= time.Now().Unix() {
		return nil, false
	}
	if subtle.ConstantTimeCompare([]byte(payload.Username), []byte(m.username)) != 1 {
		return nil, false
	}
	if subtle.ConstantTimeCompare([]byte(payload.PassFP), []byte(m.passFingerprint)) != 1 {
		return nil, false
	}
	return &payload, true
}

func (m *Manager) Login(username, password string) (string, error) {
	passOK := VerifyPassword(password, m.passwordHash)
	userOK := subtle.ConstantTimeCompare([]byte(username), []byte(m.username)) == 1
	if !userOK || !passOK {
		return "", errors.New("usuário ou senha inválidos")
	}
	now := time.Now()
	tokenStr, err := m.signToken(username, now)
	if err != nil {
		return "", err
	}

	m.mu.Lock()
	for k, s := range m.sessions {
		if now.After(s.expiresAt) {
			delete(m.sessions, k)
		}
	}
	for jti, exp := range m.revoked {
		if now.After(exp) {
			delete(m.revoked, jti)
		}
	}
	m.sessions[tokenStr] = session{username: username, expiresAt: now.Add(sessionTTL)}
	m.mu.Unlock()

	return tokenStr, nil
}

func (m *Manager) Logout(token string) {
	if payload, ok := m.parseSignedToken(token); ok {
		exp := time.Unix(payload.Exp, 0)
		m.mu.Lock()
		m.revoked[payload.JTI] = exp
		m.mu.Unlock()
		if m.revoker != nil {
			_ = m.revoker.RevokeSession(payload.JTI, exp)
		}
	}

	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
}

func (m *Manager) Validate(token string) bool {
	if strings.HasPrefix(token, "v1.") {
		payload, ok := m.parseSignedToken(token)
		if !ok {
			return false
		}
		now := time.Now()
		m.mu.Lock()
		exp, isMemRevoked := m.revoked[payload.JTI]
		if isMemRevoked && now.After(exp) {
			delete(m.revoked, payload.JTI)
			isMemRevoked = false
		}
		m.mu.Unlock()
		if isMemRevoked {
			return false
		}
		if m.revoker != nil {
			revoked, err := m.revoker.IsSessionRevoked(payload.JTI)
			if err != nil || revoked {
				return false
			}
		}
		return true
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.sessions[token]
	if !ok || time.Now().After(s.expiresAt) {
		delete(m.sessions, token)
		return false
	}
	return true
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	if remoteAddr == "" {
		return false
	}
	host := remoteAddr
	if h, _, err := net.SplitHostPort(remoteAddr); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	return ip != nil && ip.IsLoopback()
}

func isHTTPSRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if r.TLS != nil {
		return true
	}
	return isLoopbackRemoteAddr(r.RemoteAddr) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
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
