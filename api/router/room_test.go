package router

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMeetingNumberFormat(t *testing.T) {
	for number, valid := range map[string]bool{
		"01234567": true, "12345678": true, "1234567": false,
		"123456789": false, "1234567x": false, "１２３４５６７８": false,
	} {
		if got := meetingNumberPattern.MatchString(number); got != valid {
			t.Errorf("meeting number %q: got %t, want %t", number, got, valid)
		}
	}
}

func TestRoomRoutesRejectInvalidInput(t *testing.T) {
	h := roomHandler{}
	r := gin.New()
	r.POST("/rooms/:roomKey/join", h.join)
	r.GET("/rooms/:roomKey/members", h.members)
	r.POST("/rooms/:roomKey/leave", h.leave)

	for _, tc := range []struct{ method, path, message string }{
		{"POST", "/rooms/123/join", "meeting number must be 8 digits"},
		{"GET", "/rooms/123/members", "meeting number must be 8 digits"},
		{"POST", "/rooms/123/leave", "meeting number must be 8 digits"},
		{"POST", "/rooms/01234567/leave?action=invalid", "invalid leave action"},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != 400 || !strings.Contains(w.Body.String(), tc.message) {
			t.Errorf("%s %s: got %d %s", tc.method, tc.path, w.Code, w.Body.String())
		}
	}
}
