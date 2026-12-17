// Package auth issues and verifies the tokens that identify a user of the URL
// shortener.
//
// A token is a JWT signed with HMAC-SHA256 whose subject is the user
// identifier; middleware.AuthMiddleware carries it in the "auth" cookie. The
// package knows nothing about HTTP, so it can be used on its own to mint a
// token for a test or a client.
package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const userIDSize = 16

var signingMethod = jwt.SigningMethodHS256

// ErrInvalidToken means a token failed verification: it is malformed, expired,
// carries no subject, or is signed with another key or algorithm. [ParseToken]
// collapses every such case into this one error so that a caller cannot tell
// them apart from the outside.
var ErrInvalidToken = errors.New("token is not authentic")

// NewUserID generates a new user identifier: 16 random bytes from crypto/rand,
// hex-encoded into 32 characters. It fails only if the system source of
// randomness fails.
func NewUserID() (string, error) {
	b := make([]byte, userIDSize)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate the user id: %w", err)
	}

	return hex.EncodeToString(b), nil
}

// NewToken signs a token for userID with secret, valid for ttl from now. The
// token carries the issue and expiry times alongside the subject, and
// [ParseToken] requires the expiry to be present.
func NewToken(userID string, secret []byte, ttl time.Duration) (string, error) {
	now := time.Now()

	token := jwt.NewWithClaims(signingMethod, jwt.RegisteredClaims{
		Subject:   userID,
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
	})

	signed, err := token.SignedString(secret)
	if err != nil {
		return "", fmt.Errorf("failed to sign the token: %w", err)
	}

	return signed, nil
}

// ParseToken verifies value against secret and returns the user identifier in
// its subject. Any token that is not authentic — wrong signature, wrong
// algorithm, expired, or without a subject — is reported as [ErrInvalidToken].
func ParseToken(value string, secret []byte) (string, error) {
	var claims jwt.RegisteredClaims

	_, err := jwt.ParseWithClaims(value, &claims,
		func(*jwt.Token) (any, error) { return secret, nil },
		jwt.WithValidMethods([]string{signingMethod.Alg()}),
		jwt.WithExpirationRequired(),
	)
	if err != nil {
		return "", ErrInvalidToken
	}
	if claims.Subject == "" {
		return "", ErrInvalidToken
	}

	return claims.Subject, nil
}
