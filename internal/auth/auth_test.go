package auth

import (
	"errors"
	"testing"
	"time"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func TestPassword(t *testing.T) {
	hash, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if hash == "correct horse" {
		t.Fatal("hash must not be the plain password")
	}
	if !CheckPassword(hash, "correct horse") {
		t.Error("right password rejected")
	}
	if CheckPassword(hash, "wrong horse") {
		t.Error("wrong password accepted")
	}
}

func TestTokenRoundTrip(t *testing.T) {
	tokens := NewTokens(testSecret, time.Hour)
	token, expires, err := tokens.Issue(42)
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(expires) < 59*time.Minute {
		t.Errorf("expiry too soon: %v", expires)
	}
	userID, err := tokens.Verify(token)
	if err != nil {
		t.Fatal(err)
	}
	if userID != 42 {
		t.Errorf("userID = %d, want 42", userID)
	}
}

func TestTokenRejected(t *testing.T) {
	good := NewTokens(testSecret, time.Hour)
	token, _, _ := good.Issue(42)
	expiredToken, _, _ := NewTokens(testSecret, -time.Minute).Issue(42)
	otherSecretToken, _, _ := NewTokens("a-completely-different-secret-value!!", time.Hour).Issue(42)

	tests := []struct {
		name  string
		token string
	}{
		{"empty", ""},
		{"garbage", "not.a.jwt"},
		{"tampered", token[:len(token)-2] + "xx"},
		{"expired", expiredToken},
		{"signed with another secret", otherSecretToken},
		// header {"alg":"none"} payload {"sub":"42","exp":9999999999} with no signature
		{"alg none", "eyJhbGciOiJub25lIiwidHlwIjoiSldUIn0.eyJzdWIiOiI0MiIsImV4cCI6OTk5OTk5OTk5OX0."},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := good.Verify(tc.token); !errors.Is(err, ErrInvalidToken) {
				t.Errorf("err = %v, want ErrInvalidToken", err)
			}
		})
	}
}
