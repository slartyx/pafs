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
// base64url(uvarint track · uvarint user · uvarint expiry unix [· uvarint epoch] · 16 bytes HMAC-SHA256).
// The epoch is users.token_epoch when it was issued, left out while it is 0: a new password raises
// it, and TokenUser then refuses the older tokens.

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

// TokenOwner is the user a token was issued for, and the user's epoch then.
type TokenOwner struct {
	UserID, Epoch int64
}

// Sign returns a token for trackID on behalf of its owner, valid until exp.
func (s *StreamSigner) Sign(trackID int64, o TokenOwner, exp time.Time) string {
	return s.sign(purposeStream, trackID, o, exp)
}

// Verify checks a token for trackID and returns whom it was issued for (see TokenUser).
func (s *StreamSigner) Verify(tok string, trackID int64, now time.Time) (TokenOwner, error) {
	return s.verify(purposeStream, tok, trackID, now)
}

// SignCover returns a token for the cover of the release folderID (cast devices show it).
func (s *StreamSigner) SignCover(folderID int64, o TokenOwner, exp time.Time) string {
	return s.sign(purposeCover, folderID, o, exp)
}

// VerifyCover checks a cover token for folderID and returns whom it was issued for.
func (s *StreamSigner) VerifyCover(tok string, folderID int64, now time.Time) (TokenOwner, error) {
	return s.verify(purposeCover, tok, folderID, now)
}

func (s *StreamSigner) sign(purpose string, id int64, o TokenOwner, exp time.Time) string {
	p := binary.AppendUvarint(nil, uint64(id))
	p = binary.AppendUvarint(p, uint64(o.UserID))
	p = binary.AppendUvarint(p, uint64(exp.Unix()))
	if o.Epoch != 0 {
		p = binary.AppendUvarint(p, uint64(o.Epoch))
	}
	return base64.RawURLEncoding.EncodeToString(append(p, s.mac(purpose, p)...))
}

func (s *StreamSigner) verify(purpose, tok string, id int64, now time.Time) (TokenOwner, error) {
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || len(raw) <= streamMACLen {
		return TokenOwner{}, ErrBadToken
	}
	p, sum := raw[:len(raw)-streamMACLen], raw[len(raw)-streamMACLen:]
	if !hmac.Equal(sum, s.mac(purpose, p)) {
		return TokenOwner{}, ErrBadToken
	}
	var v [4]uint64 // id, user, expiry, epoch
	for i := range v {
		if i == 3 && len(p) == 0 {
			break // no epoch: 0
		}
		n := 0
		if v[i], n = binary.Uvarint(p); n <= 0 {
			return TokenOwner{}, ErrBadToken
		}
		p = p[n:]
	}
	if len(p) != 0 || int64(v[0]) != id || now.Unix() >= int64(v[2]) {
		return TokenOwner{}, ErrBadToken
	}
	return TokenOwner{UserID: int64(v[1]), Epoch: int64(v[3])}, nil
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

// TokenOwner returns the user with the current epoch, to sign tokens with.
func (s *Store) TokenOwner(ctx context.Context, userID int64) (TokenOwner, error) {
	o := TokenOwner{UserID: userID}
	err := s.pool.QueryRow(ctx, `SELECT token_epoch FROM users WHERE id = $1`, userID).Scan(&o.Epoch)
	return o, err
}

// TokenUser returns the user a verified token was issued for: the zero User when there is no such
// user any more or the password was changed since.
func (s *Store) TokenUser(ctx context.Context, o TokenOwner) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx, `SELECT `+userCols+` FROM users WHERE id = $1 AND token_epoch = $2`, o.UserID, o.Epoch).
		Scan(u.dest()...)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, nil
	}
	return u, err
}
