// Package auth handles users, argon2id password hashes and cookie sessions.
package auth

import (
	"context"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/crypto/argon2"
)

var (
	ErrInvalid  = errors.New("invalid username or password")
	ErrExists   = errors.New("username already exists")
	ErrNoUser   = errors.New("user not found")
	ErrThrottle = errors.New("too many failed logins, try again later")
)

type User struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	IsAdmin   bool      `json:"isAdmin"`
	CreatedAt time.Time `json:"createdAt"`
	// downloads: allowed by the admin (admins always), and the ban after too many of them
	CanDownload      bool       `json:"canDownload"`
	DownloadBanUntil *time.Time `json:"downloadBanUntil,omitempty"`
}

// userCols are the columns of User, in the order of (*User).dest.
const userCols = `id, username, is_admin, created_at, can_download, download_ban_until`

func (u *User) dest() []any {
	return []any{&u.ID, &u.Username, &u.IsAdmin, &u.CreatedAt, &u.CanDownload, &u.DownloadBanUntil}
}

// MayDownload: admins always, other users when the admin allowed it.
func (u User) MayDownload() bool { return u.IsAdmin || u.CanDownload }

// argon2id parameters (OWASP recommendation: 19 MiB, 2 iterations, 1 lane).
const (
	argonTime    = 2
	argonMemory  = 19 * 1024
	argonThreads = 1
	argonKeyLen  = 32
)

// hashSlots limits the password hashes computed at the same time: each takes argonMemory (19 MiB),
// so a flood of logins cannot exhaust the memory.
var hashSlots = make(chan struct{}, 4)

func HashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	key := argon2.IDKey([]byte(pw), salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	return fmt.Sprintf("$argon2id$v=19$m=%d,t=%d,p=%d$%s$%s", argonMemory, argonTime, argonThreads,
		base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(key)), nil
}

func VerifyPassword(hash, pw string) bool {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return verifyHash(hash, pw)
}

// verifyHash is VerifyPassword for callers that hold a hash slot.
func verifyHash(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var m, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &t, &p); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[4])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[5])
	if err1 != nil || err2 != nil {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, t, m, p, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummyHash keeps the login time the same for unknown users.
var dummyHash, _ = HashPassword("dummy-password-for-timing")

type Store struct {
	pool *pgxpool.Pool
	ttl  time.Duration

	mu       sync.Mutex
	failures map[failKey]*failure

	signerMu sync.Mutex
	signer   *StreamSigner // stream URL key, loaded on first use
	// app password key of Subsonic apps, loaded on first use (subsonic.go)
	subsonicAEADv cipher.AEAD
}

// Failed logins are counted per client IP and username, for the web login and the apps apart: an app
// that keeps trying an old password locks out neither the user's browser nor the others behind the
// same IP. A second, higher limit counts all failures of an IP (against trying many usernames).
const (
	failWindow  = 15 * time.Minute
	failLock    = 5 * time.Minute
	maxFails    = 5  // per IP, username and kind of login
	maxFailsIP  = 50 // per IP
	viaWeb      = "web"
	viaSubsonic = "subsonic"
)

// failKey: via and name are empty in the entry that counts all failures of an IP.
type failKey struct{ ip, via, name string }

func loginKey(ip, via, name string) failKey {
	if len(name) > 64 { // no such user; keeps the map small
		name = name[:64]
	}
	return failKey{ip, via, strings.ToLower(name)}
}

type failure struct {
	count int
	since time.Time // of the first failure in the window
	until time.Time // locked out
}

func NewStore(pool *pgxpool.Pool, ttl time.Duration) *Store {
	return &Store{pool: pool, ttl: ttl, failures: map[failKey]*failure{}}
}

func (s *Store) TTL() time.Duration { return s.ttl }

// Login checks the password and creates a session. After 5 failures within 15 minutes for one
// username from one IP (50 for the IP in all) that is locked out for 5 minutes.
func (s *Store) Login(ctx context.Context, ip, username, pw string) (string, User, error) {
	key := loginKey(ip, viaWeb, strings.TrimSpace(username))
	if s.throttled(key) {
		return "", User{}, ErrThrottle
	}
	var u User
	var hash string
	err := s.pool.QueryRow(ctx, `SELECT `+userCols+`, password_hash FROM users WHERE lower(username) = lower($1)`,
		strings.TrimSpace(username)).Scan(append(u.dest(), &hash)...)
	unknown := errors.Is(err, pgx.ErrNoRows)
	if unknown {
		hash = dummyHash
	} else if err != nil {
		return "", User{}, err
	}
	if err := s.checkLogin(ctx, key, hash, pw, unknown); err != nil {
		return "", User{}, err
	}
	tok, err := s.NewSession(ctx, u.ID)
	return tok, u, err
}

// checkLogin compares the password in a hash slot. The lockout is checked again there: of many
// logins sent at once only the first few get to try a password.
func (s *Store) checkLogin(ctx context.Context, key failKey, hash, pw string, unknown bool) error {
	select {
	case hashSlots <- struct{}{}:
		defer func() { <-hashSlots }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if s.throttled(key) {
		return ErrThrottle
	}
	if !verifyHash(hash, pw) || unknown {
		s.fail(key)
		return ErrInvalid
	}
	s.mu.Lock()
	delete(s.failures, key) // not the count of the IP: one valid account must not reset it
	s.mu.Unlock()
	return nil
}

func (s *Store) throttled(key failKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, k := range []failKey{key, {ip: key.ip}} {
		if f := s.failures[k]; f != nil && now.Before(f.until) {
			return true
		}
	}
	return false
}

// fail counts a failed login and logs it with the client IP (for fail2ban, see docs/manual.md: keep
// message and order). Attempts during a lockout are not logged.
func (s *Store) fail(key failKey) {
	s.mu.Lock()
	user, all := s.countFail(key, maxFails), s.countFail(failKey{ip: key.ip}, maxFailsIP)
	s.mu.Unlock()
	slog.Warn("login failed", "ip", key.ip, "via", key.via, "user", key.name)
	if user {
		slog.Warn("login locked", "ip", key.ip, "via", key.via, "user", key.name, "for", failLock)
	}
	if all {
		slog.Warn("login locked", "ip", key.ip, "for", failLock)
	}
}

// countFail reports whether this failure starts a lockout. s.mu is held.
func (s *Store) countFail(key failKey, limit int) bool {
	now := time.Now()
	f := s.failures[key]
	if f == nil || now.Sub(f.since) > failWindow {
		if len(s.failures) > 10000 { // bounded memory
			for k, v := range s.failures {
				if now.Sub(v.since) > failWindow && now.After(v.until) {
					delete(s.failures, k)
				}
			}
		}
		f = &failure{since: now}
		s.failures[key] = f
	}
	f.count++
	if f.count < limit {
		return false
	}
	f.count, f.since, f.until = 0, now, now.Add(failLock)
	return true
}

func (s *Store) NewSession(ctx context.Context, userID int64) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(tok))
	_, err := s.pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		sum[:], userID, time.Now().Add(s.ttl))
	return tok, err
}

// UserByToken resolves a session cookie and extends the session once half its lifetime is used.
func (s *Store) UserByToken(ctx context.Context, tok string) (User, bool, error) {
	sum := sha256.Sum256([]byte(tok))
	var u User
	var exp time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, u.username, u.is_admin, u.created_at, u.can_download, u.download_ban_until, s.expires_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > now()`, sum[:]).Scan(append(u.dest(), &exp)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, err
	}
	refreshed := false
	if time.Until(exp) < s.ttl/2 {
		if _, err := s.pool.Exec(ctx, `UPDATE sessions SET expires_at = $2 WHERE token_hash = $1`, sum[:], time.Now().Add(s.ttl)); err == nil {
			refreshed = true
		}
	}
	return u, refreshed, nil
}

func (s *Store) Logout(ctx context.Context, tok string) error {
	sum := sha256.Sum256([]byte(tok))
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, sum[:])
	return err
}

func (s *Store) PurgeExpired(ctx context.Context) {
	if _, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at < now()`); err != nil {
		slog.Warn("session purge", "err", err)
	}
}

func validate(username, pw string) error {
	if l := len(strings.TrimSpace(username)); l < 2 || l > 64 {
		return errors.New("username must be 2-64 characters")
	}
	if len(pw) < 8 {
		return errors.New("password must be at least 8 characters")
	}
	return nil
}

func (s *Store) CreateUser(ctx context.Context, username, pw string, admin bool) (User, error) {
	if err := validate(username, pw); err != nil {
		return User{}, err
	}
	hash, err := HashPassword(pw)
	if err != nil {
		return User{}, err
	}
	var u User
	err = s.pool.QueryRow(ctx, `
		INSERT INTO users (username, password_hash, is_admin)
		SELECT $1, $2, $3 WHERE NOT EXISTS (SELECT 1 FROM users WHERE lower(username) = lower($1))
		RETURNING `+userCols,
		strings.TrimSpace(username), hash, admin).Scan(u.dest()...)
	var pgErr *pgconn.PgError
	if errors.Is(err, pgx.ErrNoRows) || errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return User{}, ErrExists
	}
	return u, err
}

// SetPassword sets a new password and ends all access the old one gave: the sessions, the app
// password of the Subsonic apps and the signed links of cast devices.
func (s *Store) SetPassword(ctx context.Context, userID int64, pw string) error {
	if len(pw) < 8 {
		return errors.New("password must be at least 8 characters")
	}
	hash, err := HashPassword(pw)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2, token_epoch = token_epoch + 1 WHERE id = $1`, userID, hash)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNoUser
		}
		if _, err = tx.Exec(ctx, `DELETE FROM subsonic_keys WHERE user_id = $1`, userID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
		return err
	})
}

// ConfirmPassword checks the password of a user who is logged in already. Failures count and are
// logged like those of the login, so a stolen session cannot be used to guess it.
func (s *Store) ConfirmPassword(ctx context.Context, ip string, u User, pw string) error {
	var hash string
	if err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, u.ID).Scan(&hash); err != nil {
		return err
	}
	return s.checkLogin(ctx, loginKey(ip, viaWeb, u.Username), hash, pw, false)
}

func (s *Store) SetAdmin(ctx context.Context, userID int64, admin bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE users SET is_admin = $2 WHERE id = $1`, userID, admin)
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNoUser
	}
	return err
}

// SetCanDownload allows or forbids downloads; allowing also lifts a download ban.
func (s *Store) SetCanDownload(ctx context.Context, userID int64, can bool) error {
	tag, err := s.pool.Exec(ctx, `UPDATE users SET can_download = $2, download_ban_until = CASE WHEN $2 THEN NULL ELSE download_ban_until END
		WHERE id = $1`, userID, can)
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNoUser
	}
	return err
}

// LiftDownloadBan ends a download ban early.
func (s *Store) LiftDownloadBan(ctx context.Context, userID int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE users SET download_ban_until = NULL WHERE id = $1`, userID)
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNoUser
	}
	return err
}

func (s *Store) DeleteUser(ctx context.Context, userID int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, userID)
	if err == nil && tag.RowsAffected() == 0 {
		err = ErrNoUser
	}
	return err
}

func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+userCols+` FROM users ORDER BY lower(username)`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (User, error) {
		var u User
		err := r.Scan(u.dest()...)
		return u, err
	})
}

func (s *Store) AdminCount(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE is_admin`).Scan(&n)
	return n, err
}

// Bootstrap creates the first admin when there are no users. Without ADMIN_PASSWORD a random
// password is generated and written to the log once.
func (s *Store) Bootstrap(ctx context.Context, username, pw string) error {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	generated := pw == ""
	if generated {
		raw := make([]byte, 12)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		pw = base64.RawURLEncoding.EncodeToString(raw)
	}
	if _, err := s.CreateUser(ctx, username, pw, true); err != nil {
		return fmt.Errorf("create first admin: %w", err)
	}
	if generated {
		slog.Warn("created first admin user; change this password after logging in", "username", username, "password", pw)
	} else {
		slog.Info("created first admin user from ADMIN_USER/ADMIN_PASSWORD", "username", username)
	}
	return nil
}

// DefaultUser is the user everyone acts as with AUTH_MODE=none (favorites need a user).
func (s *Store) DefaultUser(ctx context.Context) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users ORDER BY is_admin DESC, id LIMIT 1`).
		Scan(u.dest()...)
	if errors.Is(err, pgx.ErrNoRows) {
		raw := make([]byte, 24)
		rand.Read(raw)
		return s.CreateUser(ctx, "default", base64.RawURLEncoding.EncodeToString(raw), true)
	}
	u.IsAdmin = true
	return u, err
}
