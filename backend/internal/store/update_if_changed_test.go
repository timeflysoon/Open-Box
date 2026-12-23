package store

import "testing"

func TestUpdateIfChangedSkipsWriteAndNotifyWhenUnchanged(t *testing.T) {
	s := newStore(t)
	if err := s.Save("profile", doc{N: 1}); err != nil {
		t.Fatal(err)
	}
	notifies := 0
	s.OnChange(func(name string) {
		if name == "profile" {
			notifies++
		}
	})
	var d doc
	changed, err := s.UpdateIfChanged("profile", &d, func() (bool, error) {
		if d.N != 1 {
			t.Fatalf("应读到原值: %+v", d)
		}
		return false, nil
	})
	if err != nil || changed {
		t.Fatalf("unchanged: changed=%v err=%v", changed, err)
	}
	if notifies != 0 {
		t.Fatalf("无变化不应通知 OnChange: %d", notifies)
	}
	changed, err = s.UpdateIfChanged("profile", &d, func() (bool, error) {
		d.N = 2
		return true, nil
	})
	if err != nil || !changed {
		t.Fatalf("changed: changed=%v err=%v", changed, err)
	}
	if notifies != 1 {
		t.Fatalf("有变化应通知一次: %d", notifies)
	}
	var got doc
	if ok, err := s.Load("profile", &got); err != nil || !ok || got.N != 2 {
		t.Fatalf("写入后的值不对: %+v ok=%v err=%v", got, ok, err)
	}
}
