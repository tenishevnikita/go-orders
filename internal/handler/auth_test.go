package handler

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"example.com/order-service/internal/auth"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

func TestRequireUser(t *testing.T) {
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	secret := hex.EncodeToString(key)
	tokens, err := auth.New(secret)
	require.NoError(t, err)
	_, err = auth.New("short")
	require.Error(t, err)
	_, err = tokens.Issue(" ")
	require.Error(t, err)
	valid, err := tokens.Issue("alice")
	require.NoError(t, err)
	claims := jwt.RegisteredClaims{Issuer: "orders-demo", Audience: jwt.ClaimStrings{"orders-api"}, Subject: "alice", ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Minute))}
	sign := func(c jwt.RegisteredClaims, method jwt.SigningMethod) string {
		raw, err := jwt.NewWithClaims(method, c).SignedString([]byte(secret))
		require.NoError(t, err)
		return "Bearer " + raw
	}
	expired, noExp, issuer, audience, empty := claims, claims, claims, claims, claims
	expired.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
	noExp.ExpiresAt = nil
	issuer.Issuer = "other"
	audience.Audience = jwt.ClaimStrings{"other"}
	empty.Subject = " "
	parts := strings.Split(valid, ".")
	parts[2] = strings.Repeat("A", len(parts[2]))
	for _, tc := range []struct {
		name, header string
		want         int
	}{
		{"верный", "Bearer " + valid, 204},
		{"нет заголовка", "", 401},
		{"другая схема", "Basic " + valid, 401},
		{"подмена подписи", "Bearer " + strings.Join(parts, "."), 401},
		{"истёк", sign(expired, jwt.SigningMethodHS256), 401},
		{"нет срока", sign(noExp, jwt.SigningMethodHS256), 401},
		{"издатель", sign(issuer, jwt.SigningMethodHS256), 401},
		{"аудитория", sign(audience, jwt.SigningMethodHS256), 401},
		{"нет владельца", sign(empty, jwt.SigningMethodHS256), 401},
		{"другой алгоритм", sign(claims, jwt.SigningMethodHS384), 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			handler := requireUser(tokens, func(w http.ResponseWriter, _ *http.Request, user string) {
				called = true
				require.Equal(t, "alice", user)
				w.WriteHeader(204)
			})
			req := httptest.NewRequest("GET", "/api/v1/cart", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			require.Equal(t, tc.want, rec.Code)
			require.Equal(t, tc.want == 204, called)
			if tc.want == 401 {
				require.Equal(t, "Bearer", rec.Header().Get("WWW-Authenticate"))
				require.JSONEq(t, `{"error":"Требуется авторизация","code":"UNAUTHORIZED"}`, rec.Body.String())
			}
		})
	}
}
