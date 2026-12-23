package httpx

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// SameOrigin 判断请求是否来自同源(用于 API Key 管理接口与共享服务器明文凭据接口的 CSRF 校验)。
//
// 规则与上游 v0.1.526 一致:
//   - Sec-Fetch-Site 存在时必须是 same-origin;
//   - 有 Origin 时必须能解析且 Host(含端口)与请求 Host 相同,忽略 scheme 与 userinfo;
//   - 没有 Origin 时看 Referer 的 Host;
//   - 都没有则拒绝。
func SameOrigin(r *http.Request) bool {
	if sfs := strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")); sfs != "" {
		if !strings.EqualFold(sfs, "same-origin") {
			return false
		}
	}
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return sameOriginHost(origin, r.Host)
	}
	if ref := strings.TrimSpace(r.Header.Get("Referer")); ref != "" {
		return sameOriginHost(ref, r.Host)
	}
	return false
}

func sameOriginHost(raw, reqHost string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, reqHost)
}

// RequireSameOrigin 校验同源;不通过时直接写 403 并返回 false。
func RequireSameOrigin(w http.ResponseWriter, r *http.Request) bool {
	if SameOrigin(r) {
		return true
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	body := `{"code":"INVALID_REQUEST","message":"跨源请求已被拒绝（CSRF 校验未通过）"}` + "\n"
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(body))
	return false
}
