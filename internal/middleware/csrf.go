package middleware

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
)

const (
	// CSRFCookieName stores the signed CSRF token in an HttpOnly SameSite=Lax cookie.
	CSRFCookieName = "inv_csrf"
	// CSRFHeaderName is the HTTP header HTMX sends via <body hx-headers>.
	CSRFHeaderName = "X-CSRF-Token"
	// CSRFFormField is the hidden form field fallback for non-HTMX POST forms.
	CSRFFormField = "_csrf"
	csrfNonceLen  = 32
	// maxFormBodyBytes limits request bodies on state-changing routes to prevent memory exhaustion.
	maxFormBodyBytes = 1 << 20
)

type csrfCtxKey struct{}

// GetCSRFToken returns the active signed CSRF token for the current request context.
func GetCSRFToken(ctx context.Context) string {
	if token, ok := ctx.Value(csrfCtxKey{}).(string); ok {
		return token
	}
	return ""
}

// ContextWithCSRFToken stores a CSRF token in ctx (primarily for unit tests and template helpers).
func ContextWithCSRFToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, csrfCtxKey{}, token)
}

// CSRF enforces signed double-submit CSRF validation on state-changing requests.
func CSRF(authKey []byte, cookieSecure bool) func(http.Handler) http.Handler {
	keyCopy := append([]byte(nil), authKey...)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, hasValidCookie := readAndVerifyCSRFCookie(r, keyCopy)
			if !hasValidCookie {
				var err error
				token, err = generateSignedCSRFToken(keyCopy)
				if err != nil {
					http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
					return
				}
				setCSRFCookie(w, token, cookieSecure)
			}

			if !isSafeHTTPMethod(r.Method) {
				r.Body = http.MaxBytesReader(w, r.Body, maxFormBodyBytes)
				if !hasValidCookie {
					http.Error(w, "invalid or missing CSRF cookie", http.StatusForbidden)
					return
				}
				submitted := extractSubmittedCSRFToken(r)
				if submitted == "" ||
					!verifySignedCSRFToken(keyCopy, submitted) ||
					subtle.ConstantTimeCompare([]byte(token), []byte(submitted)) != 1 {
					http.Error(w, "invalid or missing CSRF token", http.StatusForbidden)
					return
				}
			}

			ctx := ContextWithCSRFToken(r.Context(), token)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func isSafeHTTPMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodTrace:
		return true
	default:
		return false
	}
}

func extractSubmittedCSRFToken(r *http.Request) string {
	if headerVal := strings.TrimSpace(r.Header.Get(CSRFHeaderName)); headerVal != "" {
		return headerVal
	}
	return strings.TrimSpace(r.FormValue(CSRFFormField))
}

func readAndVerifyCSRFCookie(r *http.Request, key []byte) (string, bool) {
	c, err := r.Cookie(CSRFCookieName)
	if err != nil || c.Value == "" {
		return "", false
	}
	if !verifySignedCSRFToken(key, c.Value) {
		return "", false
	}
	return c.Value, true
}

func setCSRFCookie(w http.ResponseWriter, token string, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     CSRFCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func generateSignedCSRFToken(key []byte) (string, error) {
	nonce := make([]byte, csrfNonceLen)
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	encodedNonce := base64.RawURLEncoding.EncodeToString(nonce)
	sig := signCSRFNonce(key, encodedNonce)
	return encodedNonce + "." + sig, nil
}

func verifySignedCSRFToken(key []byte, token string) bool {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return false
	}
	expectedSig := signCSRFNonce(key, parts[0])
	providedBytes, err := hex.DecodeString(parts[1])
	if err != nil {
		return false
	}
	expectedBytes, err := hex.DecodeString(expectedSig)
	if err != nil {
		return false
	}
	return hmac.Equal(providedBytes, expectedBytes)
}

func signCSRFNonce(key []byte, nonce string) string {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(nonce))
	return hex.EncodeToString(mac.Sum(nil))
}
