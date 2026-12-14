// Package storage 统一文件存储抽象：本地磁盘 / 阿里云 OSS。
//
// 设计要点：
//   - objectKey 是唯一寻址键，形如「年/月/日/[业务]/日期时间-雪花ID.扩展名」，
//     由 service 层 buildObjectKey 生成，本包只负责按 key 读写，不再二次加工路径。
//   - Put 返回「可直接访问的 URL」；URL 按 expire 是否为 0 决定返回永久地址还是签名地址。
//   - PresignPut 仅 OSS 支持（前端直传）；本地存储返回 ErrDirectUploadUnsupported，
//     service 层据此判定「当前存储不支持直传」并让前端回退服务端上传。
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/config"
)

// ErrDirectUploadUnsupported 本地磁盘存储不支持前端直传（无 PresignPut 能力）。
var ErrDirectUploadUnsupported = errors.New("当前存储不支持前端直传")

// Storage 文件存储统一接口。
type Storage interface {
	// Type 存储类型标识："local" 或 "oss"。
	Type() string
	// Put 写入对象并返回其访问 URL。
	Put(ctx context.Context, objectKey string, body io.Reader, size int64, contentType string) (string, error)
	// URL 返回对象访问地址；expire>0 且为私有存储时返回带签名的临时地址，否则返回永久地址。
	URL(ctx context.Context, objectKey string, expire time.Duration) (string, error)
	// PresignPut 生成前端直传的签名 PUT 地址；不支持直传时返回 ErrDirectUploadUnsupported。
	PresignPut(ctx context.Context, objectKey string, expire time.Duration, contentType string) (string, error)
	// Exists 判断对象是否存在。
	Exists(ctx context.Context, objectKey string) (bool, error)
	// Delete 删除对象；对象不存在不视为错误（幂等）。
	Delete(ctx context.Context, objectKey string) error
}

// New 根据配置构造存储实现。type=local 用本地磁盘，type=oss 用阿里云 OSS。
func New(cfg config.Storage) (Storage, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Type)) {
	case "", "local":
		return newLocal(cfg.Local)
	case "oss":
		return newOSS(cfg.OSS)
	default:
		return nil, fmt.Errorf("未知的存储类型: %s（支持 local|oss）", cfg.Type)
	}
}

// joinURL 拼接对象访问地址：按路径段逐段转义，保留 / 作为层级分隔符。
func joinURL(domain, objectKey string) string {
	domain = strings.TrimSuffix(domain, "/")
	key := strings.TrimPrefix(objectKey, "/")
	parts := strings.Split(key, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return domain + "/" + strings.Join(parts, "/")
}

// normalizeKey 规整对象键：去掉前导 /、拒绝空键与目录穿越片段。
func normalizeKey(objectKey string) (string, error) {
	key := strings.TrimPrefix(strings.TrimSpace(objectKey), "/")
	if key == "" {
		return "", errors.New("对象键不能为空")
	}
	for _, part := range strings.Split(key, "/") {
		if part == ".." || part == "." {
			return "", fmt.Errorf("非法的对象键: %s", objectKey)
		}
	}
	if strings.Contains(key, "\\") || strings.ContainsRune(key, 0) {
		return "", fmt.Errorf("非法的对象键: %s", objectKey)
	}
	return key, nil
}
