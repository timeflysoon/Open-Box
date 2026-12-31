package clientapp

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"testing"
)

// 530:servers[].shareToClient 只有明确 false 才不共享，缺省/true 仍共享。
func TestServerSharesToClient(t *testing.T) {
	cases := []struct {
		name string
		srv  map[string]any
		want bool
	}{
		{"缺省共享", map[string]any{"id": "s1"}, true},
		{"显式开启", map[string]any{"shareToClient": true}, true},
		{"显式关闭", map[string]any{"shareToClient": false}, false},
		{"非布尔按缺省", map[string]any{"shareToClient": "false"}, true},
	}
	for _, tc := range cases {
		if got := serverSharesToClient(tc.srv); got != tc.want {
			t.Errorf("%s: serverSharesToClient=%v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestShareCodesByServerIDsHonorsShareToClient(t *testing.T) {
	servers := map[string]map[string]any{
		"s1": {"id": "s1", "name": "共享", "protocol": "shadowsocks", "address": "192.0.2.1", "port": 8388,
			"method": "aes-256-gcm", "password": "pw", "enabled": true},
		"s2": {"id": "s2", "name": "不给客户端", "protocol": "shadowsocks", "address": "192.0.2.2", "port": 8388,
			"method": "aes-256-gcm", "password": "pw", "enabled": true, "shareToClient": false},
	}
	s := newSvc(t, map[string]any{"servers": []any{servers["s1"], servers["s2"]}})
	codes, err := s.ShareCodesByServerIDs(context.Background(), []string{"s1", "s2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := codes["s1"]; !ok {
		t.Fatalf("共享服务器应出码: %+v", codes)
	}
	if _, ok := codes["s2"]; ok {
		t.Fatalf("shareToClient=false 的服务器不应出码: %+v", codes)
	}
}

// 530:配对请求带设备信息要落到 DeviceView，支持改名、删除；共享设备单独一份列表。
func TestPairedDeviceMetaRenameDelete(t *testing.T) {
	s := fileSvc(t)
	ctx := context.Background()
	if _, err := s.SetClientConfigEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	is, err := s.ClientConfig(ctx)
	if err != nil {
		t.Fatal(err)
	}
	nonce, err := s.PairGet(ctx, is.RouterID)
	if err != nil || nonce != is.Nonce {
		t.Fatalf("PairGet: %q %v", nonce, err)
	}
	key, err := pairDeriveKey(is.PairCode, is.RouterID, is.Nonce)
	if err != nil {
		t.Fatal(err)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("openbox-pair-v1:" + is.Nonce))
	proof := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	meta := DeviceMeta{ClientID: "cid-1", ReportedName: "  小明的手机\x00  ", DeviceModel: "Pixel 9", Platform: "android", AppVersion: "1.2.3"}
	if _, err := s.PairPostWithMeta(ctx, is.RouterID, is.Nonce, proof, meta); err != nil {
		t.Fatal(err)
	}
	devs, err := s.LocalDevices(ctx)
	if err != nil || len(devs) != 1 {
		t.Fatalf("LocalDevices: %+v %v", devs, err)
	}
	d := devs[0]
	if d.ClientID != "cid-1" || d.ReportedName != "小明的手机" || d.DeviceModel != "Pixel 9" || d.Platform != "android" || d.AppVersion != "1.2.3" {
		t.Fatalf("设备信息未按 530 落库/去控制字符: %+v", d)
	}
	renamed, err := s.RenameLocalDevice(ctx, d.ID, "客厅电视")
	if err != nil || renamed.Name != "客厅电视" || !renamed.CustomName {
		t.Fatalf("RenameLocalDevice: %+v %v", renamed, err)
	}
	if err := s.DeleteLocalDevice(ctx, d.ID); err != nil {
		t.Fatal(err)
	}
	if devs, _ := s.LocalDevices(ctx); len(devs) != 0 {
		t.Fatalf("删除后仍有设备: %+v", devs)
	}
	if _, err := s.RenameLocalDevice(ctx, d.ID, "x"); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("删除后改名应 not found: %v", err)
	}

	if err := s.recordShareDevice(ctx, "srv-1", "共享一", meta); err != nil {
		t.Fatal(err)
	}
	shares, err := s.ShareDevices(ctx)
	if err != nil || len(shares) != 1 {
		t.Fatalf("ShareDevices: %+v %v", shares, err)
	}
	sd := shares[0]
	if sd.ServerID != "srv-1" || sd.ServerName != "共享一" || sd.Origin != "share" || sd.Platform != "android" || sd.ReportedName != "小明的手机" {
		t.Fatalf("共享设备外形不符: %+v", sd)
	}
	sr, err := s.RenameShareDevice(ctx, sd.ID, "爸妈手机")
	if err != nil || sr.Name != "爸妈手机" || !sr.CustomName {
		t.Fatalf("RenameShareDevice: %+v %v", sr, err)
	}
	if err := s.DeleteShareDevice(ctx, sd.ID); err != nil {
		t.Fatal(err)
	}
	if shares, _ := s.ShareDevices(ctx); len(shares) != 0 {
		t.Fatalf("删除后仍有共享设备: %+v", shares)
	}
	if err := s.DeleteShareDevice(ctx, sd.ID); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("重复删除应 not found: %v", err)
	}
}
