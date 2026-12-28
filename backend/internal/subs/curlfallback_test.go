package subs

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/timeflysoon/Open-Box/backend/internal/sub"
)

func TestFetchWithCurlReadsBodyAndUserinfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("User-Agent"); got != "ua-test" {
			t.Errorf("ua = %q", got)
		}
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=10; expire=1700000000")
		_, _ = w.Write([]byte("hello-sub"))
	}))
	defer srv.Close()
	f, err := fetchWithCurl(context.Background(), srv.URL, "ua-test", nil)
	if err != nil {
		t.Fatalf("fetchWithCurl: %v", err)
	}
	if string(f.Body) != "hello-sub" {
		t.Fatalf("body = %q", f.Body)
	}
	if f.Usage == nil || f.Usage.Total == nil || *f.Usage.Total != 10 {
		t.Fatalf("usage = %+v", f.Usage)
	}
}

func TestFetchWithCurlHTTPStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no", http.StatusNotFound)
	}))
	defer srv.Close()
	_, err := fetchWithCurl(context.Background(), srv.URL, "ua", nil)
	var fe *sub.FetchError
	if !errors.As(err, &fe) || fe.StatusCode != 404 {
		t.Fatalf("err = %#v", err)
	}
}

func TestLocalProxyAndTransportError(t *testing.T) {
	old := localPanelProxyDial
	t.Cleanup(func() { localPanelProxyDial = old })
	localPanelProxyDial = func(string) bool { return true }
	u := localPanelProxyURL()
	if u == nil || u.String() != "http://127.0.0.1:7891" {
		t.Fatalf("proxy url = %v", u)
	}
	if !isTransportFetchError(&sub.FetchError{Msg: "curl: (56)"}) {
		t.Fatal("transport error not detected")
	}
	if isTransportFetchError(&sub.FetchError{Msg: "x", StatusCode: 404}) {
		t.Fatal("http status treated as transport")
	}
	if isTransportFetchError(errors.New("x")) {
		t.Fatal("plain error treated as transport")
	}
	_ = url.URL{}
}

func TestDefaultFetcherFallsBackToLocalPanelProxy(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=1; download=2; total=10; expire=1700000000")
		_, _ = io.WriteString(w, "via-proxy")
	}))
	defer proxy.Close()
	oldAddr := localPanelProxyAddr
	t.Cleanup(func() { localPanelProxyAddr = oldAddr })
	localPanelProxyAddr = strings.TrimPrefix(proxy.URL, "http://")
	s := New(nil, nil)
	f, err := s.fetch(context.Background(), "http://nonexistent.invalid.test/sub", "ua")
	if err != nil {
		t.Fatalf("fetch fallback: %v", err)
	}
	if string(f.Body) != "via-proxy" {
		t.Fatalf("body = %q", f.Body)
	}
}
