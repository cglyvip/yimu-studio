package models

import (
	"encoding/json"
	"errors"
	"net/url"
)

const (
	FishAudioTTSProtocol = "fish-audio-tts"
	FishAudioTTSPath     = "/v1/tts"
)

// UsesFishAudioTTS 只匹配显式选择原生协议的模型。其它供应商可以使用同名路径。
func (m ModelConfig) UsesFishAudioTTS() bool {
	var t struct {
		Protocol string `json:"$protocol"`
	}
	return json.Unmarshal(m.RequestTemplate, &t) == nil && t.Protocol == FishAudioTTSProtocol
}

func IsFishAudioFreeModel(id string) bool {
	return id == "s3-pro-free" || id == "s2.1-pro-free"
}

// FishAudioOrigin prevents appending a second API path or transmitting a key over HTTP
// to a remote server. Loopback HTTP is supported for isolated test backends.
func FishAudioOrigin(baseURL string) (string, error) {
	u, err := url.Parse(NormalizeUpstreamBaseURL(baseURL))
	if err != nil || u.Hostname() == "" || u.Path != "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", errors.New("Fish Audio 服务地址请填 https://api.fish.audio，不要包含 /v1/tts")
	}
	host := u.Hostname()
	if u.Scheme != "https" && !(u.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")) {
		return "", errors.New("Fish Audio 服务地址必须使用 HTTPS")
	}
	return u.Scheme + "://" + u.Host, nil
}
