// Package auth hashes passwords (bcrypt) and issues/verifies login tokens (JWT).
package auth

import (
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

// ---- Passwords ----
//
// bcrypt is a slow, salted hash made for passwords. "Slow" is on purpose:
// it makes guessing millions of passwords very expensive for an attacker.
// The salt (random bytes stored inside the hash) means two users with the
// same password still get different hashes.

// HashPassword returns a bcrypt hash safe to store in the database.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}

// CheckPassword reports whether password matches the stored hash.
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// ---- Tokens (JWT) ----
//
// A JWT is three base64 parts joined by dots: header.payload.signature
//   header:    {"alg":"HS256","typ":"JWT"}
//   payload:   {"sub":"42","exp":1767000000,"iat":...}   ← anyone can READ this
//   signature: HMAC-SHA256(header.payload, secret)        ← only we can MAKE this
// If someone changes the payload (e.g. sub 42 → 1), the signature no longer
// matches, so Verify rejects it. Never put secrets in the payload.

var ErrInvalidToken = errors.New("invalid token")

type Tokens struct {
	secret []byte
	ttl    time.Duration // how long a token is valid
}

func NewTokens(secret string, ttl time.Duration) *Tokens {
	return &Tokens{secret: []byte(secret), ttl: ttl}
}

// Issue creates a signed token for a user. It returns the token and its expiry time.
func (t *Tokens) Issue(userID int64) (string, time.Time, error) {
	now := time.Now()
	expires := now.Add(t.ttl)
	claims := jwt.RegisteredClaims{
		Subject:   strconv.FormatInt(userID, 10), // "sub": who this token belongs to
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(expires),
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.secret)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("sign token: %w", err)
	}
	return token, expires, nil
}

// Verify checks the signature and expiry, and returns the user ID inside.
func (t *Tokens) Verify(token string) (int64, error) {
	var claims jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(token, &claims,
		func(*jwt.Token) (any, error) { return t.secret, nil },
		jwt.WithValidMethods([]string{"HS256"}), // refuse "alg":"none" and other tricks
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalidToken, err)
	}
	userID, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: bad subject", ErrInvalidToken)
	}
	return userID, nil
}
