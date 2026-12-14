package storage

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/config"
)

// local 本地磁盘存储：对象落盘在 BaseDir，通过 URLPrefix + objectKey 提供静态访问。
type local struct {
	baseDir   string
	urlPrefix string
}

func newLocal(cfg config.LocalStore) (Storage, error) {
	baseDir := strings.TrimSpace(cfg.BaseDir)
	if baseDir == "" {
		baseDir = "./storage"
	}
	abs, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("解析存储目录失败: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, fmt.Errorf("创建存储目录失败: %w", err)
	}
	prefix := strings.TrimSuffix(strings.TrimSpace(cfg.URLPrefix), "/")
	if prefix == "" {
		prefix = "/static"
	}
	return &local{baseDir: abs, urlPrefix: prefix}, nil
}

func (l *local) Type() string { return "local" }

// safePath 把 objectKey 解析为 baseDir 下的绝对路径，并兜底校验目录穿越。
func (l *local) safePath(objectKey string) (string, error) {
	key, err := normalizeKey(objectKey)
	if err != nil {
		return "", err
	}
	p := filepath.Join(l.baseDir, filepath.FromSlash(key))
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	// 解析后的路径必须仍在 baseDir 内（防编码/分隔符绕过）
	if abs != l.baseDir && !strings.HasPrefix(abs, l.baseDir+string(os.PathSeparator)) {
		return "", fmt.Errorf("对象键越界: %s", objectKey)
	}
	return abs, nil
}

// localURL 拼接本地静态访问地址。
func (l *local) localURL(objectKey string) string {
	return l.urlPrefix + "/" + strings.TrimPrefix(objectKey, "/")
}

func (l *local) Put(_ context.Context, objectKey string, body io.Reader, _ int64, _ string) (string, error) {
	p, err := l.safePath(objectKey)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", fmt.Errorf("创建对象目录失败: %w", err)
	}
	// 先写临时文件再原子改名，避免半截文件对外可见
	tmp := p + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return "", fmt.Errorf("创建对象临时文件失败: %w", err)
	}
	if _, err := io.Copy(f, body); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return "", fmt.Errorf("写入对象失败: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return "", fmt.Errorf("刷盘失败: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("关闭对象文件失败: %w", err)
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("提交对象失败: %w", err)
	}
	return l.localURL(objectKey), nil
}

func (l *local) URL(_ context.Context, objectKey string, _ time.Duration) (string, error) {
	if _, err := l.safePath(objectKey); err != nil {
		return "", err
	}
	// 本地存储不做签名，URL 恒为静态前缀 + objectKey
	return l.localURL(objectKey), nil
}

func (l *local) PresignPut(_ context.Context, _ string, _ time.Duration, _ string) (string, error) {
	return "", ErrDirectUploadUnsupported
}

func (l *local) Exists(_ context.Context, objectKey string) (bool, error) {
	p, err := l.safePath(objectKey)
	if err != nil {
		return false, err
	}
	st, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return !st.IsDir(), nil
}

func (l *local) Delete(_ context.Context, objectKey string) error {
	p, err := l.safePath(objectKey)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("删除对象失败: %w", err)
	}
	return nil
}
