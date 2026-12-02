package config

import (
	"os"
	"testing"
	"time"
)

// 带 reasoning 的上游在非流式请求下会先思考很久才返回响应头。
// 默认值曾误设为 15s，导致长文案请求报 502 upstream unavailable；锁定下界防止回退。
func TestDefaultUpstreamHeaderTimeout(t *testing.T) {
	if defaultUpstreamHeaderTimeout < 60*time.Second {
		t.Fatalf("defaultUpstreamHeaderTimeout = %v，至少应为 60s，否则推理型模型非流式请求会 502", defaultUpstreamHeaderTimeout)
	}
}

func TestUpstreamHeaderTimeoutEnvOverride(t *testing.T) {
	old, had := os.LookupEnv("UPSTREAM_HEADER_TIMEOUT")
	t.Cleanup(func() {
		if had {
			_ = os.Setenv("UPSTREAM_HEADER_TIMEOUT", old)
		} else {
			_ = os.Unsetenv("UPSTREAM_HEADER_TIMEOUT")
		}
	})
	if err := os.Setenv("UPSTREAM_HEADER_TIMEOUT", "45s"); err != nil {
		t.Fatal(err)
	}
	if got := envDuration("UPSTREAM_HEADER_TIMEOUT", defaultUpstreamHeaderTimeout); got != 45*time.Second {
		t.Fatalf("envDuration = %v, want 45s", got)
	}
	if err := os.Setenv("UPSTREAM_HEADER_TIMEOUT", "not-a-duration"); err != nil {
		t.Fatal(err)
	}
	if got := envDuration("UPSTREAM_HEADER_TIMEOUT", defaultUpstreamHeaderTimeout); got != defaultUpstreamHeaderTimeout {
		t.Fatalf("非法值应回退默认值，得到 %v", got)
	}
}
