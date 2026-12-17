package auth_test

import (
	"testing"
	"time"

	"github.com/iriscript/url-shortener/internal/auth"
)

var sinkString string

const benchTTL = 30 * 24 * time.Hour

func BenchmarkNewUserID(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		userID, err := auth.NewUserID()
		if err != nil {
			b.Fatalf("NewUserID failed: %v", err)
		}
		sinkString = userID
	}
}

func BenchmarkNewToken(b *testing.B) {
	secret := []byte("bench-secret")

	b.ReportAllocs()
	for b.Loop() {
		token, err := auth.NewToken("bench-user", secret, benchTTL)
		if err != nil {
			b.Fatalf("NewToken failed: %v", err)
		}
		sinkString = token
	}
}

func BenchmarkParseToken(b *testing.B) {
	secret := []byte("bench-secret")

	token, err := auth.NewToken("bench-user", secret, benchTTL)
	if err != nil {
		b.Fatalf("failed to mint a token: %v", err)
	}

	b.ReportAllocs()
	for b.Loop() {
		userID, err := auth.ParseToken(token, secret)
		if err != nil {
			b.Fatalf("ParseToken failed: %v", err)
		}
		sinkString = userID
	}
}
