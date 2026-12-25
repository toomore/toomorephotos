package cache

import (
	"context"
	"os"
	"testing"
	"time"
)

// The Redis half runs when TEST_REDIS_URL is set:
//
//	docker run --rm -d -p 16379:6379 redis:8.4-alpine
//	TEST_REDIS_URL=redis://127.0.0.1:16379 go test ./cache/
func TestCaches(t *testing.T) {
	caches := map[string]Cache{"memory": NewMemoryCache()}
	if url := os.Getenv("TEST_REDIS_URL"); url != "" {
		rc, err := NewRedisCache(url)
		if err != nil {
			t.Fatal(err)
		}
		caches["redis"] = rc
	}
	ctx := context.Background()
	for name, c := range caches {
		t.Run(name, func(t *testing.T) {
			var got []string
			if ok, err := c.Get(ctx, "test:none", &got); ok || err != nil {
				t.Errorf("不存在的 key: ok=%v err=%v", ok, err)
			}
			if err := c.Set(ctx, "test:a", []string{"福岡", "b"}, time.Minute); err != nil {
				t.Fatal(err)
			}
			if ok, err := c.Get(ctx, "test:a", &got); !ok || err != nil || len(got) != 2 || got[0] != "福岡" {
				t.Errorf("Get = %v ok=%v err=%v", got, ok, err)
			}
			if err := c.Set(ctx, "test:b", 1, 20*time.Millisecond); err != nil {
				t.Fatal(err)
			}
			time.Sleep(60 * time.Millisecond)
			var n int
			if ok, _ := c.Get(ctx, "test:b", &n); ok {
				t.Error("過期的 key 還讀得到")
			}
			if err := c.Delete(ctx, "test:a", "test:none"); err != nil {
				t.Fatal(err)
			}
			if ok, _ := c.Get(ctx, "test:a", &got); ok {
				t.Error("刪除後還讀得到")
			}
			if err := c.Delete(ctx); err != nil {
				t.Errorf("沒有 key 的 Delete: %v", err)
			}
		})
	}
}
