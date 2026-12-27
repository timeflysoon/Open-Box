package store

import (
	"sync"
	"testing"
)

// 写成功后要通知一次;回调里读同一个键不能把自己锁死(通知在放锁之后)。
func TestOnChangeNotifiesAfterUnlock(t *testing.T) {
	s := newStore(t)
	var mu sync.Mutex
	var names []string
	readBack := 0
	s.OnChange(func(name string) {
		mu.Lock()
		names = append(names, name)
		mu.Unlock()
		var d doc
		if ok, err := s.Load(name, &d); err == nil && ok {
			readBack++
		}
	})

	if err := s.Save("profile", doc{N: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.Update("groups", &doc{}, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete("nodes"); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	got := append([]string{}, names...)
	mu.Unlock()
	want := []string{"profile", "groups", "nodes"}
	if len(got) != len(want) {
		t.Fatalf("通知: %v,期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("通知: %v,期望 %v", got, want)
		}
	}
	// profile 与 groups 写进去了,回调里都读得回来(nodes 删掉了读不到)
	if readBack != 2 {
		t.Fatalf("回调里应能读到刚写的两份,实际 %d", readBack)
	}
}

// 写入失败不通知;回调 panic 不影响写入结果(数据已经落库)。
func TestOnChangeOnlyOnSuccessAndSwallowsPanic(t *testing.T) {
	s := newStore(t)
	calls := 0
	s.OnChange(func(string) {
		calls++
		panic("回调自己的问题")
	})
	if err := s.Save("a", doc{N: 1}); err != nil {
		t.Fatalf("回调 panic 不该让写入失败: %v", err)
	}
	if calls != 1 {
		t.Fatalf("应通知一次,实际 %d", calls)
	}
	// 非法名字:写入前就被挡掉,不该通知
	if err := s.Save("bad name", doc{}); err == nil {
		t.Fatal("非法名字应报错")
	}
	if calls != 1 {
		t.Fatalf("失败的写入不该通知,实际 %d", calls)
	}
}

// 再注册一次就替换掉旧的(同一时刻只有一个回调)。
func TestOnChangeReplaces(t *testing.T) {
	s := newStore(t)
	first, second := 0, 0
	s.OnChange(func(string) { first++ })
	s.OnChange(func(string) { second++ })
	if err := s.Save("a", doc{N: 1}); err != nil {
		t.Fatal(err)
	}
	if first != 0 || second != 1 {
		t.Fatalf("旧回调 %d / 新回调 %d,应只有新的被调用", first, second)
	}
}

// AddOnChange 只追加不替换;OnChange 替换主回调不影响附加监听;
// 任一附加监听 panic 不阻断后续监听与写入。
func TestAddOnChangeAppendsAndIsolatesPanic(t *testing.T) {
	s := newStore(t)
	var got []string
	s.AddOnChange(func(name string) { got = append(got, "a:"+name) })
	s.OnChange(func(name string) { got = append(got, "main:"+name) })
	s.AddOnChange(func(string) { panic("extra panic") })
	s.AddOnChange(func(name string) { got = append(got, "c:"+name) })

	if err := s.Save("profile", doc{N: 1}); err != nil {
		t.Fatal(err)
	}
	s.OnChange(func(name string) { got = append(got, "newmain:"+name) })
	if err := s.Save("groups", doc{N: 2}); err != nil {
		t.Fatal(err)
	}
	s.OnChange(nil)
	if err := s.Save("nodes", doc{N: 3}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"main:profile", "a:profile", "c:profile",
		"newmain:groups", "a:groups", "c:groups",
		"a:nodes", "c:nodes",
	}
	if len(got) != len(want) {
		t.Fatalf("通知序列=%v want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("通知序列=%v want=%v", got, want)
		}
	}
}
