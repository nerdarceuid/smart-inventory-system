package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type stubAuthVerifier struct {
	actor service.Actor
	err   error
}

func (s stubAuthVerifier) AuthenticateSession(context.Context, string) (service.Actor, error) {
	return s.actor, s.err
}

func TestRequireAuthAndRole(t *testing.T) {
	protected := RequireAuth(stubAuthVerifier{err: service.ErrUnauthorized}, false)(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}),
	)

	// Browser navigation without session -> 303 redirect to /login
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	protected.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("expected 303 -> /login, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// HTMX request without session -> 401 with HX-Redirect: /login
	hxReq := httptest.NewRequest(http.MethodGet, "/", nil)
	hxReq.Header.Set("HX-Request", "true")
	hxRec := httptest.NewRecorder()
	protected.ServeHTTP(hxRec, hxReq)
	if hxRec.Code != http.StatusUnauthorized || hxRec.Header().Get("HX-Redirect") != "/login" {
		t.Fatalf("expected 401 + HX-Redirect=/login, got %d %q", hxRec.Code, hxRec.Header().Get("HX-Redirect"))
	}

	// Viewer hitting Admin route -> 403 Forbidden
	adminOnly := RequireAuth(stubAuthVerifier{
		actor: service.Actor{UserID: 7, Email: "viewer@local", Role: store.UsersRoleVIEWER},
	}, false)(RequireRole(store.UsersRoleADMIN)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))

	vReq := httptest.NewRequest(http.MethodGet, "/users", nil)
	vReq.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "valid-token"})
	vRec := httptest.NewRecorder()
	adminOnly.ServeHTTP(vRec, vReq)
	if vRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer on admin route, got %d", vRec.Code)
	}
}

func TestCSRFMiddleware(t *testing.T) {
	key := []byte("unit-test-32-byte-csrf-auth-key!!")
	h := CSRF(key, false)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(GetCSRFToken(r.Context())))
	}))

	// GET issues signed cookie + context token
	getReq := httptest.NewRequest(http.MethodGet, "/login", nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET, got %d", getRec.Code)
	}
	token := getRec.Body.String()
	cookies := getRec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != CSRFCookieName || !cookies[0].HttpOnly {
		t.Fatalf("expected HttpOnly inv_csrf cookie, got %+v", cookies)
	}

	// POST without header/form token -> 403
	badPost := httptest.NewRequest(http.MethodPost, "/login", nil)
	badPost.AddCookie(cookies[0])
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badPost)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF token, got %d", badRec.Code)
	}

	// POST with matching X-CSRF-Token header -> 200
	goodHeaderPost := httptest.NewRequest(http.MethodPost, "/login", nil)
	goodHeaderPost.AddCookie(cookies[0])
	goodHeaderPost.Header.Set(CSRFHeaderName, token)
	goodHeaderRec := httptest.NewRecorder()
	h.ServeHTTP(goodHeaderRec, goodHeaderPost)
	if goodHeaderRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid X-CSRF-Token, got %d", goodHeaderRec.Code)
	}

	// POST with matching _csrf form field -> 200
	form := url.Values{}
	form.Set(CSRFFormField, token)
	goodFormPost := httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(form.Encode()))
	goodFormPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	goodFormPost.AddCookie(cookies[0])
	goodFormRec := httptest.NewRecorder()
	h.ServeHTTP(goodFormRec, goodFormPost)
	if goodFormRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid _csrf form field, got %d", goodFormRec.Code)
	}
}

func TestClientIPProxyTrust(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("X-Forwarded-For", "203.0.113.9")

	if got := ClientIP(req, false); got != "127.0.0.1" {
		t.Fatalf("expected RemoteAddr IP when proxy headers untrusted, got %q", got)
	}
	if got := ClientIP(req, true); got != "203.0.113.9" {
		t.Fatalf("expected X-Forwarded-For IP when proxy headers trusted, got %q", got)
	}
}
