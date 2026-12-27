package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Stream tokens: cast devices fetch the audio themselves and cannot send the session cookie, so
// they get URLs with ?st=<token>. A token is bound to one track and one user and expires; it is
// base64url(uvarint track · uvarint user · uvarint expiry unix · 16 bytes HMAC-SHA256).

const (
	streamKeyName = "stream_key"
	streamMACLen  = 16
)

var ErrBadToken = errors.New("invalid or expired stream token")

type StreamSigner struct {
	key []byte
}

func NewStreamSigner(key []byte) *StreamSigner { return &StreamSigner{key: key} }

// The purpose goes into the MAC: a cover token for folder 5 never opens track 5.
const (
	purposeStream = "pafs-stream\x00"
	purposeCover  = "pafs-cover\x00"
)

func (s *StreamSigner) mac(purpose string, payload []byte) []byte {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(purpose))
	m.Write(payload)
	return m.Sum(nil)[:streamMACLen]
}

// Sign returns a token for trackID on behalf of userID, valid until exp.
func (s *StreamSigner) Sign(trackID, userID int64, exp time.Time) string {
	return s.sign(purposeStream, trackID, userID, exp)
}

// Verify checks a token for trackID and returns the user it was issued for.
func (s *StreamSigner) Verify(tok string, trackID int64, now time.Time) (int64, error) {
	return s.verify(purposeStream, tok, trackID, now)
}

// SignCover returns a token for the cover of the release folderID (cast devices show it).
func (s *StreamSigner) SignCover(folderID, userID int64, exp time.Time) string {
	return s.sign(purposeCover, folderID, userID, exp)
}

// VerifyCover checks a cover token for folderID and returns the user it was issued for.
func (s *StreamSigner) VerifyCover(tok string, folderID int64, now time.Time) (int64, error) {
	return s.verify(purposeCover, tok, folderID, now)
}

func (s *StreamSigner) sign(purpose string, id, userID int64, exp time.Time) string {
	p := binary.AppendUvarint(nil, uint64(id))
	p = binary.AppendUvarint(p, uint64(userID))
	p = binary.AppendUvarint(p, uint64(exp.Unix()))
	return base64.RawURLEncoding.EncodeToString(append(p, s.mac(purpose, p)...))
}

func (s *StreamSigner) verify(purpose, tok string, trackID int64, now time.Time) (int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || len(raw) <= streamMACLen {
		return 0, ErrBadToken
	}
	p, sum := raw[:len(raw)-streamMACLen], raw[len(raw)-streamMACLen:]
	if !hmac.Equal(sum, s.mac(purpose, p)) {
		return 0, ErrBadToken
	}
	var v [3]uint64
	for i := range v {
		n := 0
		if v[i], n = binary.Uvarint(p); n <= 0 {
			return 0, ErrBadToken
		}
		p = p[n:]
	}
	if len(p) != 0 || int64(v[0]) != trackID || now.Unix() >= int64(v[2]) {
		return 0, ErrBadToken
	}
	return int64(v[1]), nil
}

// StreamSigner loads the signing key from the database, creating it on first use.
func (s *Store) StreamSigner(ctx context.Context) (*StreamSigner, error) {
	s.signerMu.Lock()
	defer s.signerMu.Unlock()
	if s.signer != nil {
		return s.signer, nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	// two processes starting at once: ON CONFLICT keeps the first key, both read it back
	if _, err := s.pool.Exec(ctx, `INSERT INTO secrets (name, value) VALUES ($1, $2) ON CONFLICT (name) DO NOTHING`, streamKeyName, key); err != nil {
		return nil, err
	}
	if err := s.pool.QueryRow(ctx, `SELECT value FROM secrets WHERE name = $1`, streamKeyName).Scan(&key); err != nil {
		return nil, err
	}
	s.signer = NewStreamSigner(key)
	return s.signer, nil
}

// UserByID returns a user (zero User when it does not exist).
func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1`, id).
		Scan(u.dest()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, nil
	}
	return u, err
}
