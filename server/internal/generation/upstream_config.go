package generation

import (
	"errors"
	"fmt"

	"github.com/qq788538-dotcom/tvmao-drama/server/internal/models"
)

// 首次启动 settings 里还没有 base_domain / upstream_api_key（种子数据不带 Key）。
// 错误文案直接写进任务 error 列、显示在画布节点上，必须是用户能照着做的中文。
var (
	ErrUpstreamKeyNotConfigured = errors.New("未配置上游 API Key，请在设置中填写后重试")
	ErrBaseDomainNotConfigured  = errors.New("未配置上游地址（base_domain），请在设置中填写后重试")
)

// upstreamCredentials 现读本次调用要用的 Key 与上游地址（每次请求现读 settings）。
// 走 models.ResolveUpstream 解析：模型单独配了上游就用模型的，否则回落全局（Key 走 upstreamKey）。
func (s *Service) upstreamCredentials(userID int64, model *models.ModelConfig) (apiKey, baseDomain string, err error) {
	return s.upstreamCredentialsForTask(userID, model, "")
}

// upstreamCredentialsForTask 与 upstreamCredentials 相同，但把解析钉在指定指纹对应的上游账号上。
// 提交时记下指纹的任务，续轮询/重试只能问同一个账号，否则会拿着 A 账号的 task_id 去问 B 账号。
func (s *Service) upstreamCredentialsForTask(userID int64, model *models.ModelConfig, fingerprint string) (apiKey, baseDomain string, err error) {
	global := models.GlobalWithKey(s.settings, func() (string, error) {
		if s.upstreamKey == nil {
			return "", nil
		}
		return s.upstreamKey.Resolve(userID)
	})
	baseDomain, apiKey, err = models.ResolveUpstreamForTask(model, global, fingerprint)
	if err != nil {
		if errors.Is(err, models.ErrUpstreamRouteChanged) {
			return "", "", err
		}
		return "", "", fmt.Errorf("load upstream config: %w", err)
	}
	if apiKey == "" {
		return "", "", ErrUpstreamKeyNotConfigured
	}
	if baseDomain == "" {
		return "", "", ErrBaseDomainNotConfigured
	}
	return apiKey, baseDomain, nil
}
