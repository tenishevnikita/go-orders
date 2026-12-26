package auth

import (
	"errors"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	issuer   = "orders-demo"
	audience = "orders-api"
)

type Tokens struct{ key []byte }

func New(secret string) (*Tokens, error) {
	if len(strings.TrimSpace(secret)) < 32 {
		return nil, errors.New("для JWT_SECRET нужен случайный ключ длиной не менее 32 байт")
	}
	return &Tokens{key: []byte(secret)}, nil
}

func validSubject(id string) bool {
	return strings.TrimSpace(id) != "" && !strings.ContainsRune(id, '\x00')
}

func (t *Tokens) Issue(userID string) (string, error) {
	if !validSubject(userID) {
		return "", errors.New("нужен идентификатор пользователя")
	}
	claims := jwt.RegisteredClaims{
		Issuer: issuer, Audience: jwt.ClaimStrings{audience}, Subject: userID,
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(15 * time.Minute)),
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(t.key)
}

func (t *Tokens) Verify(raw string) (string, bool) {
	var claims jwt.RegisteredClaims
	token, err := jwt.ParseWithClaims(raw, &claims, func(*jwt.Token) (any, error) { return t.key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(), jwt.WithIssuer(issuer), jwt.WithAudience(audience))
	if err != nil || !token.Valid || !validSubject(claims.Subject) {
		return "", false
	}
	return claims.Subject, true
}
