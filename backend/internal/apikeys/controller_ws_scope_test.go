package apikeys

import (
	"reflect"
	"testing"
)

// 526 真机矩阵：/connections 要 connections:read，/memory 与 /traffic 要 overview:read，/logs 要 logs:read。
func TestControllerWebSocketScopes(t *testing.T) {
	cases := []struct {
		path string
		want []string
	}{
		{"/api/controller-ws/connections", []string{"connections:read"}},
		{"/api/controller-ws/memory", []string{"overview:read"}},
		{"/api/controller-ws/traffic", []string{"overview:read"}},
		{"/api/controller-ws/logs", []string{"logs:read"}},
	}
	for _, tc := range cases {
		got, hard := routePolicy("GET", tc.path)
		if hard || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v hard=%v want %v", tc.path, got, hard, tc.want)
		}
	}
}
