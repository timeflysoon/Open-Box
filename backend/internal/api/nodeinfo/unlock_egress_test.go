package nodeinfo

import (
	"net/http"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/nodeunlock"
)

func TestUnlockEgressErrorMapping(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code int
		body string
	}{
		{"conflict", nodeunlock.ErrEgressConflict, http.StatusConflict, `{"error":"同一出口正在测速，请稍后重试"}`},
		{"canceled", nodeunlock.ErrEgressCanceled, http.StatusRequestTimeout, `{"error":"请求已取消"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := doUnlock(&fakeUnlock{err: c.err}, http.MethodPost, "/api/openbox/node-info/n1/unlock", "")
			if rec.Code != c.code {
				t.Fatalf("status=%d, want %d, body=%s", rec.Code, c.code, rec.Body)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != c.body {
				t.Fatalf("body=%s, want %s", got, c.body)
			}
		})
	}
}
