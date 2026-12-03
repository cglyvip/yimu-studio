package imagehost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"strings"
)

func uploadImage(ctx context.Context, client *http.Client, c Config, name string, data []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	file, err := form.CreateFormFile("source", path.Base(name))
	if err != nil {
		return "", err
	}
	if _, err := file.Write(data); err != nil {
		return "", err
	}
	if err := form.WriteField("key", c.APIKey); err != nil {
		return "", err
	}
	if c.Expiration != "" {
		if err := form.WriteField("expiration", c.Expiration); err != nil {
			return "", err
		}
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.Endpoint, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", c.APIKey)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	response, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(response) > 2<<20 {
		return "", errors.New("图床响应无效")
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("图床返回 HTTP %d", resp.StatusCode)
	}
	// Chevereto 官方响应：{"status_code":200,"success":{"message":"...","code":200},"image":{"url":"..."}}。
	// success 是对象而不是布尔值；只看 HTTP 200 或把 success 当真/假都不可靠。
	var result struct {
		StatusCode int `json:"status_code"`
		Success    struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		} `json:"success"`
		Image struct {
			URL string `json:"url"`
		} `json:"image"`
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(response, &result); err != nil {
		return "", errors.New("图床响应不是 JSON")
	}
	if result.StatusCode != 200 || result.Success.Code != 200 {
		if result.Error.Message != "" {
			return "", fmt.Errorf("图床上传失败: %s", result.Error.Message)
		}
		if result.Success.Message != "" {
			return "", fmt.Errorf("图床上传失败: %s", result.Success.Message)
		}
		return "", errors.New("图床上传失败")
	}
	return safeImageURL(result.Image.URL)
}

func safeImageURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("图床返回了不安全的图片地址")
	}
	return u.String(), nil
}
