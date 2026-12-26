package handler

import (
	"net/http"
	"strings"

	"example.com/order-service/internal/auth"
)

func requireUser(tokens *auth.Tokens, next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, raw, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if ok && strings.EqualFold(scheme, "Bearer") && len(r.Header.Values("Authorization")) == 1 {
			if userID, valid := tokens.Verify(raw); valid {
				next(w, r, userID)
				return
			}
		}
		w.Header().Set("WWW-Authenticate", "Bearer")
		writeJSON(w, http.StatusUnauthorized, errorResponse{Error: "Требуется авторизация", Code: "UNAUTHORIZED"})
	}
}
