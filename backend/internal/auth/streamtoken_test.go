package auth

import (
	"strings"
	"testing"
	"time"
)

func TestStreamToken(t *testing.T) {
	s := NewStreamSigner([]byte("0123456789abcdef0123456789abcdef"))
	now := time.Unix(1_800_000_000, 0)
	tok := s.Sign(4711, TokenOwner{UserID: 3}, now.Add(time.Hour))
	if strings.ContainsAny(tok, "+/=") {
		t.Fatalf("token %q is not URL-safe", tok)
	}
	if u, err := s.Verify(tok, 4711, now); err != nil || u != (TokenOwner{UserID: 3}) {
		t.Fatalf("valid token: owner %+v, err %v", u, err)
	}
	if _, err := s.Verify(tok, 4712, now); err == nil {
		t.Error("token accepted for another track")
	}
	if _, err := s.Verify(tok, 4711, now.Add(time.Hour)); err == nil {
		t.Error("expired token accepted")
	}
	other := NewStreamSigner([]byte("another key, another key, abcdef"))
	if _, err := other.Verify(tok, 4711, now); err == nil {
		t.Error("token accepted with another key")
	}
	raw := []byte(tok)
	raw[2] ^= 1
	if _, err := s.Verify(string(raw), 4711, now); err == nil {
		t.Error("tampered token accepted")
	}
	for _, bad := range []string{"", "x", "!!!", tok[:len(tok)-1]} {
		if _, err := s.Verify(bad, 4711, now); err == nil {
			t.Errorf("garbage %q accepted", bad)
		}
	}

	// cover tokens: same format, another purpose – neither opens the other
	ctok := s.SignCover(4711, TokenOwner{UserID: 3}, now.Add(time.Hour))
	if u, err := s.VerifyCover(ctok, 4711, now); err != nil || u != (TokenOwner{UserID: 3}) {
		t.Fatalf("valid cover token: owner %+v, err %v", u, err)
	}
	if _, err := s.Verify(ctok, 4711, now); err == nil {
		t.Error("cover token accepted as stream token")
	}
	if _, err := s.VerifyCover(tok, 4711, now); err == nil {
		t.Error("stream token accepted as cover token")
	}
	if _, err := s.VerifyCover(ctok, 4712, now); err == nil {
		t.Error("cover token accepted for another release")
	}

	// the epoch travels in the token; without one (tokens of older versions) it is 0
	etok := s.Sign(4711, TokenOwner{UserID: 3, Epoch: 300}, now.Add(time.Hour))
	if o, err := s.Verify(etok, 4711, now); err != nil || o != (TokenOwner{UserID: 3, Epoch: 300}) {
		t.Fatalf("token with epoch: owner %+v, err %v", o, err)
	}
	if len(etok) <= len(tok) {
		t.Error("epoch 0 is not left out")
	}
}
