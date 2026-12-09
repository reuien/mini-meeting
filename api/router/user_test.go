package router

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestReadCredentials(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"valid", `{"username":" alice ","password":" pass "}`, true},
		{"missing password", `{"username":"alice"}`, false},
		{"blank username", `{"username":" ","password":"pass"}`, false},
		{"malformed JSON", `{"username":`, false},
		{"bcrypt limit", `{"username":"alice","password":"` + strings.Repeat("x", 73) + `"}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/login", strings.NewReader(tc.body))
			input, ok := readCredentials(c)
			if ok != tc.valid {
				t.Fatalf("valid = %t, want %t", ok, tc.valid)
			}
			if ok && (input.Username != "alice" || input.Password != " pass ") {
				t.Fatal("username should be trimmed and password preserved")
			}
			if !ok && w.Code != http.StatusBadRequest {
				t.Fatalf("got %d, want 400", w.Code)
			}
		})
	}
}

func TestMeWithoutSession(t *testing.T) {
	w := httptest.NewRecorder()
	r := gin.New()
	r.GET("/me", auth{}.me)
	r.ServeHTTP(w, httptest.NewRequest("GET", "/me", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("got %d, want 401", w.Code)
	}
}

func TestSessionCookie(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	auth{secureCookie: true}.setCookie(c, "test-token", 60)
	cookies := w.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("got %d cookies, want 1", len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != sessionCookie || cookie.Value != "test-token" || !cookie.HttpOnly ||
		!cookie.Secure || cookie.SameSite != http.SameSiteLaxMode || cookie.Path != "/" || cookie.MaxAge != 60 {
		t.Fatalf("unexpected session cookie: %+v", cookie)
	}
}
