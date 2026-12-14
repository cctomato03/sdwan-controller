package storage

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/config"
)

func newTestLocal(t *testing.T) *local {
	t.Helper()
	st, err := newLocal(config.LocalStore{BaseDir: t.TempDir(), URLPrefix: "/static"})
	if err != nil {
		t.Fatalf("newLocal: %v", err)
	}
	l, ok := st.(*local)
	if !ok {
		t.Fatalf("expected *local, got %T", st)
	}
	return l
}

func TestLocalPutURLExistsDelete(t *testing.T) {
	l := newTestLocal(t)
	ctx := context.Background()

	key := "2026/01/02/biz/dir/doc.txt"
	body := "hello sdwan storage"
	got, err := l.Put(ctx, key, strings.NewReader(body), int64(len(body)), "text/plain")
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if !strings.HasSuffix(got, "/static/"+key) {
		t.Errorf("URL = %q, want suffix /static/%s", got, key)
	}

	// URL 一致
	if u, _ := l.URL(ctx, key, 0); u != got {
		t.Errorf("URL = %q, Put returned %q", u, got)
	}
	// Exists
	if ok, _ := l.Exists(ctx, key); !ok {
		t.Error("Exists = false, want true")
	}
	// PresignPut 不支持直传
	if _, err := l.PresignPut(ctx, key, time.Minute, ""); err != ErrDirectUploadUnsupported {
		t.Errorf("PresignPut err = %v, want ErrDirectUploadUnsupported", err)
	}
	// Type
	if l.Type() != "local" {
		t.Errorf("Type = %q", l.Type())
	}
	// 落盘内容 + 目录权限语义（内容一致性最重要）
	raw, err := os.ReadFile(filepath.Join(l.baseDir, filepath.FromSlash(key)))
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if string(raw) != body {
		t.Errorf("content = %q, want %q", raw, body)
	}
	// Delete
	if err := l.Delete(ctx, key); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if ok, _ := l.Exists(ctx, key); ok {
		t.Error("Exists after delete = true")
	}
	// Delete 幂等（不存在不报错）
	if err := l.Delete(ctx, key); err != nil {
		t.Errorf("Delete twice: %v", err)
	}
}

func TestLocalPutIfChanged(t *testing.T) {
	l := newTestLocal(t)
	ctx := context.Background()
	key := "a/b/c.bin"

	// 第一次写入
	url1, err := l.Put(ctx, key, strings.NewReader("v1"), 2, "")
	if err != nil {
		t.Fatal(err)
	}
	// 内容未变：再写一次，确认 URL 不变（幂等）
	url2, err := l.Put(ctx, key, strings.NewReader("v1"), 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if url1 != url2 {
		t.Errorf("unchanged write: url1=%q url2=%q", url1, url2)
	}
	// 内容变化：重写
	url3, err := l.Put(ctx, key, strings.NewReader("v2"), 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if url3 != url1 {
		t.Errorf("changed write: url3=%q, expected %q", url3, url1)
	}
}

func TestNormalizeKeyRejectsTraversal(t *testing.T) {
	for _, bad := range []string{"", "/../etc/passwd", "a/../../b", "a\\..\\b", "/x\x00y"} {
		if _, err := normalizeKey(bad); err == nil {
			t.Errorf("normalizeKey(%q) = nil error, want error", bad)
		}
	}
	for _, good := range []string{"2026/01/02/a.txt", "/2026/01/02/a.txt"} {
		k, err := normalizeKey(good)
		if err != nil {
			t.Errorf("normalizeKey(%q) err = %v", good, err)
		}
		if strings.Contains(k, "..") || strings.HasPrefix(k, "/") {
			t.Errorf("normalizeKey(%q) = %q, want cleaned relative key", good, k)
		}
	}
}

func TestLocalSafePathRejectsEscape(t *testing.T) {
	l := newTestLocal(t)
	if _, err := l.safePath("../../etc/passwd"); err == nil {
		t.Error("safePath escape = nil error, want error")
	}
	if _, err := l.safePath("ok/relative.txt"); err != nil {
		t.Errorf("safePath valid = %v", err)
	}
}

func TestNewFactory(t *testing.T) {
	if _, err := New(config.Storage{Type: "local", Local: config.LocalStore{BaseDir: t.TempDir()}}); err != nil {
		t.Errorf("New(local) = %v", err)
	}
	if _, err := New(config.Storage{Type: "unknown"}); err == nil {
		t.Error("New(unknown) = nil error, want error")
	}
	var _ io.Reader = strings.NewReader("")
}
