package engine

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
)

func TestInvokeHelloAndUnknownMethod(t *testing.T) {
	out := Invoke([]byte(`{"protocol":1,"method":"hello"}`))
	var resp struct {
		Protocol int
		OK       bool
		Value    struct {
			Implementation string `json:"implementation"`
			Protocol       int    `json:"protocol"`
		}
		Error string
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		t.Fatalf("响应不是 JSON: %v %q", err, out)
	}
	if !resp.OK || resp.Protocol != 1 || resp.Value.Implementation != "go-native" || resp.Value.Protocol != 1 {
		t.Fatalf("hello 响应不对: %+v", resp)
	}
	out2 := Invoke([]byte(`{"protocol":1,"method":"no-such-method"}`))
	if !strings.Contains(string(out2), `"ok":false`) || !strings.Contains(string(out2), "未知方法") {
		t.Fatalf("未知方法应回 ok:false: %s", out2)
	}
	if len(Methods()) == 0 || Methods()[0] != "activationState" {
		t.Fatalf("方法清单异常: %v", Methods())
	}
}

// 进程内共用一份注册表:并发调用由互斥锁串行化,不应出现数据竞争或错误结果。
func TestInvokeConcurrent(t *testing.T) {
	req := []byte(`{"protocol":1,"method":"routingFingerprint","args":[{}]}`)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out := Invoke(req)
			if !strings.Contains(string(out), `"ok":true`) {
				t.Errorf("routingFingerprint 应成功: %s", out)
			}
		}()
	}
	wg.Wait()
}
