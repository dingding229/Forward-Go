package panel

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

var b64 = base64.RawURLEncoding
var jwtHeader = b64.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,32}$`)

func secretEqual(a, b string) bool {
	x, y := sha256.Sum256([]byte(a)), sha256.Sum256([]byte(b))
	return subtle.ConstantTimeCompare(x[:], y[:]) == 1
}

type credentials struct {
	name, hash string
	ver        int64
}

func admin(db *sql.DB) (c credentials, err error) {
	err = db.QueryRow(`SELECT u.value,h.value,CAST(v.value AS INTEGER) FROM settings u, settings h, settings v WHERE u.key='admin_user' AND h.key='admin_hash' AND v.key='token_version'`).Scan(&c.name, &c.hash, &c.ver)
	return
}
func jwtSecret(db *sql.DB) (string, error) {
	if v := os.Getenv("JWT_SECRET"); v != "" {
		return v, nil
	}
	v, err := randomHex(32)
	if err != nil {
		return "", err
	}
	if _, err = db.Exec(`INSERT OR IGNORE INTO settings VALUES('jwt_secret',?)`, v); err != nil {
		return "", err
	}
	err = db.QueryRow(`SELECT value FROM settings WHERE key='jwt_secret'`).Scan(&v)
	return v, err
}
func passwordValid(user, pass string) error {
	if utf8.RuneCountInString(pass) < 8 || len(pass) > 72 || strings.EqualFold(user, pass) {
		return bad("密码至少 8 位、最多 72 字节，且不能与用户名相同")
	}
	return nil
}
func replacePassword(db *sql.DB, c credentials, pass string) error {
	if err := passwordValid(c.name, pass); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE settings SET value=? WHERE key='admin_hash' AND (SELECT CAST(value AS INTEGER) FROM settings WHERE key='token_version')=?`, string(hash), c.ver)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return &apiError{409, "密码已被修改，请重试"}
	}
	if _, err = tx.Exec(`UPDATE settings SET value=CAST(value AS INTEGER)+1 WHERE key='token_version'`); err != nil {
		return err
	}
	return tx.Commit()
}

func ResetPassword(pass string) (err error) {
	dir, err := panelDataDir()
	if err != nil {
		return err
	}
	db, err := openDB(dir)
	if err != nil {
		return err
	}
	defer db.Close()
	c, err := admin(db)
	defer func() {
		writeAudit(db, auditSpec{"auth.cli_reset", "auth", "命令行重置密码"}, "", c.name, 0, err == nil)
	}()
	if errors.Is(err, sql.ErrNoRows) {
		return errors.New("尚未注册管理员")
	}
	if err != nil {
		return err
	}
	return replacePassword(db, c, pass)
}

type claims struct {
	Subject string `json:"sub"`
	Expires int64  `json:"exp"`
	Version int64  `json:"ver"`
}

func (s *server) signature(data string) []byte {
	m := hmac.New(sha256.New, []byte(s.secret))
	m.Write([]byte(data))
	return m.Sum(nil)
}
func (s *server) issue(c credentials, exp int64) string {
	b, _ := json.Marshal(claims{c.name, exp, c.ver})
	data := jwtHeader + "." + b64.EncodeToString(b)
	return data + "." + b64.EncodeToString(s.signature(data))
}
func bearer(r *http.Request) string {
	if len(r.Header.Values("Authorization")) != 1 {
		return ""
	}
	parts := strings.Fields(r.Header.Get("Authorization"))
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}
func (s *server) verify(token string) bool {
	p := strings.Split(token, ".")
	if len(p) != 3 || p[0] != jwtHeader {
		return false
	}
	sign, err := b64.DecodeString(p[2])
	if err != nil || !hmac.Equal(sign, s.signature(p[0]+"."+p[1])) {
		return false
	}
	raw, err := b64.DecodeString(p[1])
	if err != nil {
		return false
	}
	var cl claims
	if json.Unmarshal(raw, &cl) != nil || time.Now().Unix() >= cl.Expires {
		return false
	}
	c, err := admin(s.db)
	return err == nil && cl.Version == c.ver && secretEqual(c.name, cl.Subject)
}

func (s *server) authReply(w http.ResponseWriter, c credentials) {
	exp := time.Now().Add(7 * 24 * time.Hour).Unix()
	output(w, 200, map[string]any{"token": s.issue(c, exp), "expires_at": exp})
}
func (s *server) authStatus(w http.ResponseWriter, r *http.Request) error {
	_, err := admin(s.db)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	output(w, 200, map[string]bool{"initialized": err == nil})
	return nil
}
func (s *server) register(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Key      string `json:"setup_key"`
		Username string
		Password string
	}
	if err := decode(w, r, &b); err != nil {
		return err
	}
	if _, err := admin(s.db); !errors.Is(err, sql.ErrNoRows) {
		if err != nil {
			return err
		}
		return &apiError{409, "管理员已注册"}
	}
	a, err := s.authLimits.begin(r.Context(), authSource(s.clientIP(r)))
	if err != nil {
		return err
	}
	defer a.close()
	key := sha256.Sum256([]byte(b.Key))
	s.authStateMu.Lock()
	ready := s.setupReady
	valid := subtle.ConstantTimeCompare(key[:], s.setupHash[:]) == 1
	s.authStateMu.Unlock()
	if !ready {
		return &apiError{409, "管理员已注册"}
	}
	if !valid {
		return a.finish(false, &apiError{401, "注册密钥错误"})
	}
	if !usernamePattern.MatchString(b.Username) {
		return bad("用户名须为 3–32 位字母、数字、下划线、点或连字符")
	}
	if err := passwordValid(b.Username, b.Password); err != nil {
		return err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(b.Password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	err = func() error {
		s.authStateMu.Lock()
		defer s.authStateMu.Unlock()
		if !s.setupReady {
			return &apiError{409, "管理员已注册"}
		}
		if _, err := s.db.Exec(`INSERT INTO settings VALUES ('admin_user',?),('admin_hash',?)`, b.Username, string(h)); err != nil {
			return err
		}
		s.setupReady = false
		s.setupHash = [32]byte{}
		return nil
	}()
	if err != nil {
		return err
	}
	a.finish(true, nil)
	c, err := admin(s.db)
	if err != nil {
		return err
	}
	s.authReply(w, c)
	return nil
}
func (s *server) login(w http.ResponseWriter, r *http.Request) error {
	var b struct{ Username, Password string }
	if err := decode(w, r, &b); err != nil {
		return err
	}
	a, err := s.authLimits.begin(r.Context(), authSource(s.clientIP(r)))
	if err != nil {
		return err
	}
	defer a.close()
	c, err := admin(s.db)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err := a.check(func() bool {
		return err == nil && bcrypt.CompareHashAndPassword([]byte(c.hash), []byte(b.Password)) == nil && secretEqual(b.Username, c.name)
	}, &apiError{401, "用户名或密码错误"}); err != nil {
		return err
	}
	s.authReply(w, c)
	return nil
}
func (s *server) password(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Old string `json:"old_password"`
		New string `json:"new_password"`
	}
	if err := decode(w, r, &b); err != nil {
		return err
	}
	if err := s.withAdminPassword(r, b.Old, &apiError{400, "旧密码错误"}, func(c credentials) error {
		if err := replacePassword(s.db, c, b.New); err != nil {
			return err
		}
		s.invalidateReset(c.ver)
		return nil
	}); err != nil {
		return err
	}
	output(w, 200, map[string]bool{"ok": true})
	return nil
}

// withAdminPassword shares the credential budget across password changes and backups.
func (s *server) withAdminPassword(r *http.Request, password string, mismatch *apiError, verified func(credentials) error) error {
	a, err := s.authLimits.begin(r.Context(), authSource(s.clientIP(r)))
	if err != nil {
		return err
	}
	defer a.close()
	c, err := admin(s.db)
	if err != nil {
		return err
	}
	if err := a.check(func() bool {
		return bcrypt.CompareHashAndPassword([]byte(c.hash), []byte(password)) == nil
	}, mismatch); err != nil {
		return err
	}
	return verified(c)
}

func (s *server) invalidateReset(version int64) {
	s.authStateMu.Lock()
	defer s.authStateMu.Unlock()
	if s.code.version == version {
		s.code = resetCode{}
	}
}

type resetCode struct {
	hash     [32]byte
	expires  time.Time
	failures int
	version  int64
}

func newCode() (string, error) {
	const digits = "23456789"
	const letters = "ABCDEFGHJKMNPQRSTUVWXYZ"
	b := make([]byte, 9)
	b[4] = '-'
	for i := range b {
		if i == 4 {
			continue
		}
		alphabet := digits
		if i%2 == 1 {
			alphabet = letters
		}
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
		if err != nil {
			return "", err
		}
		b[i] = alphabet[n.Int64()]
	}
	return string(b), nil
}

// allowForgot is called with authStateMu held. Its bounded, fixed-window
// counters are separate from failures so a forgot request can't lock a login.
func (s *server) allowForgot(ip string, now time.Time) bool {
	w := s.forgotWindows[ip]
	if !now.Before(w.until) {
		if s.forgotWindows == nil {
			s.forgotWindows = make(map[string]logWindow)
		}
		if _, exists := s.forgotWindows[ip]; !exists && len(s.forgotWindows) >= maxAttempts {
			var oldest string
			var until time.Time
			for k, v := range s.forgotWindows {
				if oldest == "" || v.until.Before(until) {
					oldest, until = k, v.until
				}
			}
			delete(s.forgotWindows, oldest)
		}
		w = logWindow{until: now.Add(10 * time.Minute)}
	}
	if w.count >= 3 {
		return false
	}
	w.count++
	s.forgotWindows[ip] = w
	return true
}

func (s *server) forgot(w http.ResponseWriter, r *http.Request) error {
	ip := s.clientIP(r)
	s.authStateMu.Lock()
	now := time.Now()
	allowed := s.allowForgot(authSource(ip), now)
	var name, issued string
	if allowed {
		if c, err := admin(s.db); err == nil {
			name = c.name
			if now.Sub(s.lastCode) >= time.Minute && (!now.Before(s.code.expires) || s.code.version != c.ver) {
				if code, err := newCode(); err == nil {
					issued = code
					s.lastCode = now
					s.code = resetCode{hash: sha256.Sum256([]byte(code)), expires: now.Add(15 * time.Minute), version: c.ver}
				}
			}
		}
	}
	s.authStateMu.Unlock()
	if issued != "" {
		slog.Info("[Forward-Go] 密码重置码: " + issued + "（15 分钟内有效，仅可使用一次）")
	}
	if allowed {
		writeAudit(s.db, forgotAudit, ip, name, 0, true)
	}
	output(w, 200, map[string]bool{"ok": true})
	return nil
}
func (s *server) reset(w http.ResponseWriter, r *http.Request) error {
	var b struct {
		Code     string
		Password string `json:"new_password"`
	}
	if err := decode(w, r, &b); err != nil {
		return err
	}
	a, err := s.authLimits.begin(r.Context(), authSource(s.clientIP(r)))
	if err != nil {
		return err
	}
	defer a.close()
	c, err := admin(s.db)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	candidate := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(b.Code))))
	s.authStateMu.Lock()
	usable := err == nil && time.Now().Before(s.code.expires) && s.code.version == c.ver && s.code.failures < maxIPFailures
	valid := subtle.ConstantTimeCompare(candidate[:], s.code.hash[:]) == 1 && usable
	if usable && !valid {
		// Keep the expiry even when guesses exhaust the code. An anonymous
		// forgot request must not issue another one before that expiry.
		s.code.failures++
	}
	s.authStateMu.Unlock()
	if !valid {
		return a.finish(false, &apiError{401, "重置码错误或已失效"})
	}
	if err = replacePassword(s.db, c, b.Password); err != nil {
		return err
	}
	s.invalidateReset(c.ver)
	a.finish(true, nil)
	output(w, 200, map[string]bool{"ok": true})
	return nil
}
