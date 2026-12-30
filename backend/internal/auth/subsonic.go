package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// Subsonic / OpenSubsonic apps log in with an app password per user, chosen in the settings (see
// migrations 0020, 0021): it must not be the login password, can be revoked, and only opens /rest.
// The Subsonic token scheme (t = md5(password + s)) needs it in clear here, so it is stored sealed
// with a server key.

const subsonicKeyName = "subsonic_key"

var (
	ErrNoSubsonicAuth     = errors.New("no credentials")
	ErrSubsonicAPIKey     = errors.New("api keys are not supported: log in with username and app password")
	ErrSubsonicBadAuth    = errors.New("wrong username or password")
	ErrSubsonicPassword   = errors.New("the app password needs 8 to 128 characters")
	ErrSubsonicTries      = errors.New("too many new app passwords, try again in a few minutes")
	ErrSubsonicSamePasswd = errors.New("use another password than your login password: the app password is kept retrievable for the subsonic token login")
)

// SubsonicCreds are the credentials of a Subsonic request.
type SubsonicCreds struct {
	User, Password, Token, Salt, APIKey string
}

func (s *Store) subsonicAEAD(ctx context.Context) (cipher.AEAD, error) {
	s.signerMu.Lock()
	defer s.signerMu.Unlock()
	if s.subsonicAEADv != nil {
		return s.subsonicAEADv, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	// two processes starting at once: ON CONFLICT keeps the first key, both read it back
	if _, err := s.pool.Exec(ctx, `INSERT INTO secrets (name, value) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING`, subsonicKeyName, key); err != nil {
		return nil, err
	}
	if err := s.pool.QueryRow(ctx, `SELECT value FROM secrets WHERE name = $1`, subsonicKeyName).Scan(&key); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	s.subsonicAEADv = aead
	return aead, nil
}

// SetSubsonicPassword sets the user's app password; an old one stops working.
func (s *Store) SetSubsonicPassword(ctx context.Context, userID int64, pw string) error {
	if n := utf8.RuneCountInString(pw); n < 8 || n > 128 {
		return ErrSubsonicPassword
	}
	var hash string
	if err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE id = $1`, userID).Scan(&hash); err != nil {
		return err
	}
	// the answer tells whether pw is the login password: only a few tries
	key := failKey{via: "app password", name: strconv.FormatInt(userID, 10)}
	s.mu.Lock()
	f := s.failures[key]
	locked := f != nil && time.Now().Before(f.until)
	last := !locked && s.countFail(key, maxFails)
	s.mu.Unlock()
	if locked {
		return ErrSubsonicTries
	}
	if last {
		slog.Warn("app password changes locked", "user id", userID, "for", failLock)
	}
	if VerifyPassword(hash, pw) {
		return ErrSubsonicSamePasswd
	}
	aead, err := s.subsonicAEAD(ctx)
	if err != nil {
		return err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	sealed := aead.Seal(nonce, nonce, []byte(pw), nil)
	_, err = s.pool.Exec(ctx, `INSERT INTO subsonic_keys (user_id, sealed) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET sealed = EXCLUDED.sealed, created_at = now(), last_used_at = NULL`, userID, sealed)
	return err
}

// DeleteSubsonicPassword revokes the app password.
func (s *Store) DeleteSubsonicPassword(ctx context.Context, userID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM subsonic_keys WHERE user_id = $1`, userID)
	return err
}

// SubsonicPassword returns the user's own app password ("" when there is none), to show it in the
// settings. It is kept sealed but retrievable anyway (the token login needs it in clear).
func (s *Store) SubsonicPassword(ctx context.Context, userID int64) (string, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT sealed FROM subsonic_keys WHERE user_id = $1`, userID).Scan(&sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	aead, err := s.subsonicAEAD(ctx)
	if err != nil {
		return "", err
	}
	n := aead.NonceSize()
	if len(sealed) < n {
		return "", errors.New("broken subsonic key")
	}
	pw, err := aead.Open(nil, sealed[:n], sealed[n:], nil)
	return string(pw), err
}

// SubsonicInfo says whether the user has an app password, since when and when it was last used.
func (s *Store) SubsonicInfo(ctx context.Context, userID int64) (created, lastUsed *time.Time, err error) {
	err = s.pool.QueryRow(ctx, `SELECT created_at, last_used_at FROM subsonic_keys WHERE user_id = $1`, userID).Scan(&created, &lastUsed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil
	}
	return created, lastUsed, err
}

// SubsonicLogin checks the credentials of a Subsonic request: the username with the app password
// as token + salt or in clear (p=, also enc:<hex>). Failures lock out like those of the web login,
// counted apart from it.
func (s *Store) SubsonicLogin(ctx context.Context, ip string, c SubsonicCreds) (User, error) {
	if c.APIKey != "" {
		return User{}, ErrSubsonicAPIKey
	}
	key := loginKey(ip, viaSubsonic, strings.TrimSpace(c.User))
	if s.throttled(key) {
		return User{}, ErrThrottle
	}
	var u User
	if c.User == "" || (c.Password == "" && (c.Token == "" || c.Salt == "")) {
		return User{}, ErrNoSubsonicAuth
	}
	var sealed []byte
	err := s.pool.QueryRow(ctx, `SELECT u.id, u.username, u.is_admin, u.created_at, u.can_download, u.download_ban_until, k.sealed FROM users u
		JOIN subsonic_keys k ON k.user_id = u.id WHERE lower(u.username) = lower($1)`, strings.TrimSpace(c.User)).
		Scan(append(u.dest(), &sealed)...)
	if errors.Is(err, pgx.ErrNoRows) {
		s.fail(key)
		return User{}, ErrSubsonicBadAuth
	}
	if err != nil {
		return User{}, err
	}
	aead, err := s.subsonicAEAD(ctx)
	if err != nil {
		return User{}, err
	}
	n := aead.NonceSize()
	if len(sealed) < n {
		return User{}, errors.New("broken subsonic key")
	}
	pw, err := aead.Open(nil, sealed[:n], sealed[n:], nil)
	if err != nil {
		return User{}, err
	}
	if !subsonicMatch(string(pw), c) {
		s.fail(key)
		return User{}, ErrSubsonicBadAuth
	}
	s.subsonicUsed(ctx, u.ID)
	return u, nil
}

// subsonicMatch compares the app password with t = md5(password + s), or with p (clear or enc:hex).
func subsonicMatch(pw string, c SubsonicCreds) bool {
	if c.Token != "" {
		sum := md5.Sum([]byte(pw + c.Salt))
		return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(strings.ToLower(c.Token))) == 1
	}
	p := c.Password
	if rest, ok := strings.CutPrefix(p, "enc:"); ok {
		b, err := hex.DecodeString(rest)
		if err != nil {
			return false
		}
		p = string(b)
	}
	return subtle.ConstantTimeCompare([]byte(p), []byte(pw)) == 1
}

// subsonicUsed notes the use, at most once a minute (apps send a request per track and cover).
func (s *Store) subsonicUsed(ctx context.Context, userID int64) {
	s.pool.Exec(ctx, `UPDATE subsonic_keys SET last_used_at = now()
		WHERE user_id = $1 AND (last_used_at IS NULL OR last_used_at < now() - interval '1 minute')`, userID)
}
