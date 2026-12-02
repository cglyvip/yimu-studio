package models

import (
	"errors"
	"testing"
)

func poolModel(keys ...string) *ModelConfig {
	ep := ConnectionEndpoint{BaseURL: "https://pool.example/v1/", CatalogPath: "/v1/models"}
	ep.APIKeys = keys
	return &ModelConfig{ConnectionID: "conn-pool", ConnectionEndpoints: []ConnectionEndpoint{ep}}
}

// 同一连接的多个 Key 按顺序轮询；地址带 /v1 也要规范化。
func TestResolveUpstreamRoundRobinsKeys(t *testing.T) {
	m := poolModel("sk-one-1111", "sk-two-2222", "sk-three-3333")
	want := []string{"sk-one-1111", "sk-two-2222", "sk-three-3333", "sk-one-1111"}
	for i, expected := range want {
		base, key, err := ResolveUpstream(m, nil)
		if err != nil {
			t.Fatalf("第 %d 次解析失败: %v", i, err)
		}
		if base != "https://pool.example" || key != expected {
			t.Fatalf("第 %d 次解析为 %q %q，应为 %q", i, base, key, expected)
		}
	}
}

// 多个地址的 Key 一起参与轮询：先按地址顺序，再按地址内的 Key 顺序。
func TestResolveUpstreamRoundRobinsAcrossEndpoints(t *testing.T) {
	m := &ModelConfig{ConnectionID: "conn-pool", ConnectionEndpoints: []ConnectionEndpoint{
		{BaseURL: "https://a.example", APIKeys: []string{"sk-a1", "sk-a2"}},
		{BaseURL: "https://b.example", APIKeys: []string{"sk-b1"}},
	}}
	seen := map[string]string{}
	for i := 0; i < 6; i++ {
		base, key, err := ResolveUpstream(m, nil)
		if err != nil {
			t.Fatal(err)
		}
		seen[key] = base
	}
	if len(seen) != 3 || seen["sk-a1"] != "https://a.example" || seen["sk-b1"] != "https://b.example" {
		t.Fatalf("轮询没有覆盖全部地址与 Key: %v", seen)
	}
}

// 重试/续轮询要钉在同一个上游账号上：指纹命中即可拿到同一对地址与 Key。
func TestResolveUpstreamForTaskPinsFingerprint(t *testing.T) {
	m := poolModel("sk-one-1111", "sk-two-2222")
	base, key, err := ResolveUpstream(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	fp := UpstreamFingerprint(base, key)
	for i := 0; i < 3; i++ {
		gotBase, gotKey, err := ResolveUpstreamForTask(m, nil, fp)
		if err != nil || gotBase != base || gotKey != key {
			t.Fatalf("指纹续跑应固定在同一 Key：%q %q %v", gotBase, gotKey, err)
		}
	}
	// 换掉全部 Key 后旧指纹不再存在，必须报错而不是偷偷换账号。
	replaced := poolModel("sk-new-9999")
	if _, _, err := ResolveUpstreamForTask(replaced, nil, fp); !errors.Is(err, ErrUpstreamRouteChanged) {
		t.Fatalf("旧指纹消失应返回 ErrUpstreamRouteChanged，实际 %v", err)
	}
}

// PeekUpstream 只看第一个凭据，不推进轮询游标。
func TestPeekUpstreamDoesNotAdvance(t *testing.T) {
	m := poolModel("sk-one-1111", "sk-two-2222")
	for i := 0; i < 2; i++ {
		base, key, err := PeekUpstream(m, nil)
		if err != nil || base != "https://pool.example" || key != "sk-one-1111" {
			t.Fatalf("Peek 第 %d 次为 %q %q %v", i, base, key, err)
		}
	}
}

// 未勾选"免费试用账户"确认的预设连接一律拒绝，避免按刊例价扣费。
func TestResolveUpstreamRefusesUnconfirmedPreset(t *testing.T) {
	m := &ModelConfig{
		ConnectionID: "conn-agnes", ConnectionPreset: PresetAgnesCN,
		ConnectionEndpoints: []ConnectionEndpoint{{BaseURL: "https://api.agnes-ai.cn", APIKeys: []string{"key-cn"}}},
	}
	if _, _, err := ResolveUpstream(m, nil); !errors.Is(err, ErrConnectionFreeTrialUnconfirmed) {
		t.Fatalf("未确认时应拒绝，实际 %v", err)
	}
	m.ConnectionFreeTrialConfirmed = true
	if base, key, err := ResolveUpstream(m, nil); err != nil || base != "https://api.agnes-ai.cn" || key != "key-cn" {
		t.Fatalf("确认后应放行：%q %q %v", base, key, err)
	}
}

// 在途任务先判断原账号是否仍在；未确认不能掩盖指纹失效，也不能返回凭据。
func TestResolveUpstreamForTaskUnconfirmedFingerprintPriority(t *testing.T) {
	for _, tc := range []struct {
		name string
		base string
		key  string
		fp   string
		want error
	}{
		{"matching", "https://api.agnes-ai.cn", "key-cn", UpstreamFingerprint("https://api.agnes-ai.cn", "key-cn"), ErrConnectionFreeTrialUnconfirmed},
		{"removed_key", "https://api.agnes-ai.cn", "key-new", UpstreamFingerprint("https://api.agnes-ai.cn", "key-old"), ErrUpstreamRouteChanged},
		{"changed_endpoint", "https://new.example", "key-cn", UpstreamFingerprint("https://old.example", "key-cn"), ErrUpstreamRouteChanged},
		{"empty_pool", "", "", UpstreamFingerprint("https://api.agnes-ai.cn", "key-cn"), ErrUpstreamRouteChanged},
		{"legacy_no_fingerprint", "https://api.agnes-ai.cn", "key-cn", "", ErrConnectionFreeTrialUnconfirmed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &ModelConfig{
				ConnectionID: t.Name(), ConnectionPreset: PresetAgnesCN,
				ConnectionEndpoints: []ConnectionEndpoint{{BaseURL: tc.base, APIKeys: []string{tc.key}}},
			}
			if base, key, err := ResolveUpstreamForTask(m, nil, tc.fp); !errors.Is(err, tc.want) || base != "" || key != "" {
				t.Fatalf("base=%q key=%q err=%v, want %v without credentials", base, key, err, tc.want)
			}
			if base, key, err := PeekUpstream(m, nil); !errors.Is(err, ErrConnectionFreeTrialUnconfirmed) || base != "" || key != "" {
				t.Fatalf("unconfirmed Peek must remain blocked: base=%q key=%q err=%v", base, key, err)
			}
		})
	}
	// 旧单地址连接也遵循同样的优先级。
	m := &ModelConfig{ConnectionID: t.Name(), ConnectionPreset: PresetAgnesCN,
		ConnectionBaseURL: "https://legacy.example/v1/", ConnectionAPIKey: "key-legacy"}
	fp := UpstreamFingerprint("https://legacy.example", "key-legacy")
	if _, _, err := ResolveUpstreamForTask(m, nil, fp); !errors.Is(err, ErrConnectionFreeTrialUnconfirmed) {
		t.Fatalf("matching legacy account: %v", err)
	}
	m.ConnectionAPIKey = "key-replaced"
	if _, _, err := ResolveUpstreamForTask(m, nil, fp); !errors.Is(err, ErrUpstreamRouteChanged) {
		t.Fatalf("removed legacy account: %v", err)
	}
}

// 旧数据只有单地址单 Key 时仍然可用。
func TestResolveUpstreamLegacyConnectionShape(t *testing.T) {
	m := &ModelConfig{ConnectionID: "conn-legacy", ConnectionBaseURL: "https://legacy.example/v1/", ConnectionAPIKey: "sk-legacy"}
	base, key, err := ResolveUpstream(m, nil)
	if err != nil || base != "https://legacy.example" || key != "sk-legacy" {
		t.Fatalf("旧连接形态解析失败: %q %q %v", base, key, err)
	}
}
