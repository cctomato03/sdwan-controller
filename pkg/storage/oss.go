package storage

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/aliyun/aliyun-oss-go-sdk/oss"

	"github.com/cctomato03/sdwan-controller/internal/config"
)

// ossStore 阿里云 OSS 存储：支持公有读/私有读 + 签名 URL + 前端直传签名。
type ossStore struct {
	bucket     *oss.Bucket
	bucketName string
	endpoint   string
	domain     string
	private    bool
	signSecs   int
}

func newOSS(cfg config.OSSStore) (Storage, error) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		return nil, fmt.Errorf("OSS 存储缺少 endpoint 配置")
	}
	bucketName := strings.TrimSpace(cfg.Bucket)
	if bucketName == "" {
		return nil, fmt.Errorf("OSS 存储缺少 bucket 配置")
	}
	if strings.TrimSpace(cfg.AccessKey) == "" || strings.TrimSpace(cfg.SecretKey) == "" {
		return nil, fmt.Errorf("OSS 存储缺少 access_key/secret_key 配置")
	}
	client, err := oss.New(endpoint, cfg.AccessKey, cfg.SecretKey)
	if err != nil {
		return nil, fmt.Errorf("初始化 OSS 客户端失败: %w", err)
	}
	bucket, err := client.Bucket(bucketName)
	if err != nil {
		return nil, fmt.Errorf("获取 OSS bucket 失败: %w", err)
	}
	domain := strings.TrimSuffix(strings.TrimSpace(cfg.Domain), "/")
	if domain != "" && !strings.HasPrefix(domain, "http://") && !strings.HasPrefix(domain, "https://") {
		domain = "https://" + domain
	}
	signSecs := cfg.SignExpire
	if signSecs <= 0 {
		signSecs = 900
	}
	// endpoint 去掉协议前缀，用于拼 bucket 默认域名
	bare := strings.TrimPrefix(strings.TrimPrefix(endpoint, "https://"), "http://")
	return &ossStore{
		bucket:     bucket,
		bucketName: bucketName,
		endpoint:   bare,
		domain:     domain,
		private:    cfg.Private,
		signSecs:   signSecs,
	}, nil
}

func (o *ossStore) Type() string { return "oss" }

func (o *ossStore) Put(ctx context.Context, objectKey string, body io.Reader, _ int64, contentType string) (string, error) {
	key, err := normalizeKey(objectKey)
	if err != nil {
		return "", err
	}
	var opts []oss.Option
	if contentType != "" {
		opts = append(opts, oss.ContentType(contentType))
	}
	if err := o.bucket.PutObject(key, body, opts...); err != nil {
		return "", fmt.Errorf("OSS 上传失败: %w", err)
	}
	return o.URL(ctx, key, 0)
}

func (o *ossStore) URL(_ context.Context, objectKey string, expire time.Duration) (string, error) {
	key, err := normalizeKey(objectKey)
	if err != nil {
		return "", err
	}
	// 私有 bucket 一律返回签名地址（自定义域名同样可用）
	if o.private {
		secs := o.signSecs
		if expire > 0 {
			secs = int(expire.Seconds())
		}
		signed, err := o.bucket.SignURL(key, oss.HTTPGet, int64(secs))
		if err != nil {
			return "", fmt.Errorf("OSS 生成签名 URL 失败: %w", err)
		}
		return signed, nil
	}
	if o.domain != "" {
		return joinURL(o.domain, key), nil
	}
	// 公有读：bucket 默认域名 https://{bucket}.{endpoint}/{key}
	return joinURL("https://"+o.bucketName+"."+o.endpoint, key), nil
}

func (o *ossStore) PresignPut(_ context.Context, objectKey string, expire time.Duration, _ string) (string, error) {
	key, err := normalizeKey(objectKey)
	if err != nil {
		return "", err
	}
	secs := o.signSecs
	if expire > 0 {
		secs = int(expire.Seconds())
	}
	signed, err := o.bucket.SignURL(key, oss.HTTPPut, int64(secs))
	if err != nil {
		return "", fmt.Errorf("OSS 生成上传签名失败: %w", err)
	}
	return signed, nil
}

func (o *ossStore) Exists(_ context.Context, objectKey string) (bool, error) {
	key, err := normalizeKey(objectKey)
	if err != nil {
		return false, err
	}
	ok, err := o.bucket.IsObjectExist(key)
	if err != nil {
		return false, fmt.Errorf("OSS 校验对象存在失败: %w", err)
	}
	return ok, nil
}

func (o *ossStore) Delete(_ context.Context, objectKey string) error {
	key, err := normalizeKey(objectKey)
	if err != nil {
		return err
	}
	if err := o.bucket.DeleteObject(key); err != nil {
		// OSS 删除不存在的对象不报错；这里对 NoSuchKey 也做幂等兜底
		if ossErr, ok := err.(oss.ServiceError); ok && ossErr.Code == "NoSuchKey" {
			return nil
		}
		return fmt.Errorf("OSS 删除对象失败: %w", err)
	}
	return nil
}
