package service

// 公开入网接口的 HMAC 签名与防重放校验。
//
// 背景：/public/sdwan/enroll、/enroll/status、/enroll/claim 三个入口无需登录主体，
// 仅凭入网令牌（Bearer 明文）识别租户。令牌一旦在引导链路中泄露，攻击者可在
// 有效期内重放提交/状态/领取请求。本文件在控制器侧提供可选的签名校验：
//
//   - 签名密钥为入网令牌明文本身，无需额外分发密钥；
//   - canonical 绑定请求方法、路径、时间戳、nonce、令牌与 SN，跨接口/跨节点不可复用；
//   - 时间窗 ±5 分钟限制重放的时间跨度；
//   - nonce 通过 Cache.SetNX 在 10 分钟窗口内一次性占用，杜绝窗口内重复提交。
//
// 开关 sdwan.controller.require_enroll_signature 默认关闭（兼容既有 Agent 与
// 引导工具）；开启后三个入口必须携带 timestamp/nonce/signature。

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

const (
	// sdwanEnrollSignatureWindow 允许的客户端时钟偏差（前/后各 5 分钟）。
	sdwanEnrollSignatureWindow = 5 * time.Minute
	// sdwanEnrollNonceTTL nonce 去重窗口；必须大于时间窗，避免窗口内重放。
	sdwanEnrollNonceTTL = 10 * time.Minute
	// sdwanEnrollNonceKey nonce 缓存键前缀。
	sdwanEnrollNonceKey = "sdwan:enroll:nonce:"
	// sdwanEnrollNonceMaxLen nonce 长度上限，避免超长键占用缓存。
	sdwanEnrollNonceMaxLen = 128
)

// 公开入网入口路径。签名 canonical 绑定路径，必须与 Agent 侧完全一致。
const (
	sdwanEnrollPathSubmit = "/api/v1/public/sdwan/enroll"
	sdwanEnrollPathStatus = "/api/v1/public/sdwan/enroll/status"
	sdwanEnrollPathClaim  = "/api/v1/public/sdwan/enroll/claim"
)

// sdwanRequireEnrollSignature 返回是否强制校验入网签名。
func (s *Service) sdwanRequireEnrollSignature() bool {
	if s == nil || s.Cfg == nil {
		return false
	}
	return s.Cfg.SDWAN.Controller.RequireEnrollSignature
}

// sdwanEnrollCanonical 生成待签名字符串。
//
// 采用换行分隔的固定字段顺序，避免拼接歧义：
//
//	METHOD\nPATH\ntimestamp\nnonce\ntoken\nsn
func sdwanEnrollCanonical(method, path string, timestamp int64, nonce, token, sn string) string {
	var b strings.Builder
	b.Grow(len(method) + len(path) + len(nonce) + len(token) + len(sn) + 64)
	b.WriteString(strings.ToUpper(strings.TrimSpace(method)))
	b.WriteByte('\n')
	b.WriteString(path)
	b.WriteByte('\n')
	b.WriteString(strconv.FormatInt(timestamp, 10))
	b.WriteByte('\n')
	b.WriteString(nonce)
	b.WriteByte('\n')
	b.WriteString(token)
	b.WriteByte('\n')
	b.WriteString(sn)
	return b.String()
}

// sdwanEnrollSign 计算 HMAC-SHA256 十六进制签名（小写）。
func sdwanEnrollSign(token, canonical string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// verifySDWANEnrollSignature 校验公开入网请求的签名与防重放。
//
// 开关关闭时直接放行；开启后依次校验字段完整性、时间窗、HMAC 与 nonce 一次性。
// 所有失败统一返回 errs.ErrEnrollSignature（70113），不泄露具体失败原因，
// 避免成为令牌/签名探测的侧信道。
func (s *Service) verifySDWANEnrollSignature(
	ctx context.Context,
	plain, method, path string,
	timestamp int64,
	nonce, signature, sn string,
) error {
	if !s.sdwanRequireEnrollSignature() {
		return nil
	}
	nonce = strings.TrimSpace(nonce)
	signature = strings.TrimSpace(signature)
	if timestamp <= 0 || nonce == "" || signature == "" || len(nonce) > sdwanEnrollNonceMaxLen {
		return errs.ErrEnrollSignature
	}

	// 时间窗：双向 5 分钟，容忍客户端时钟偏差。
	now := time.Now()
	ts := time.Unix(timestamp, 0)
	delta := now.Sub(ts)
	if delta < 0 {
		delta = -delta
	}
	if delta > sdwanEnrollSignatureWindow {
		return errs.ErrEnrollSignature
	}

	canonical := sdwanEnrollCanonical(method, path, timestamp, nonce, plain, sn)
	expected := sdwanEnrollSign(plain, canonical)
	got, err := hex.DecodeString(signature)
	if err != nil || len(got) != sha256.Size {
		return errs.ErrEnrollSignature
	}
	want, err := hex.DecodeString(expected)
	if err != nil {
		return errs.ErrEnrollSignature
	}
	if !hmac.Equal(got, want) {
		return errs.ErrEnrollSignature
	}

	// 签名正确后才占用 nonce：错误签名不会消耗合法客户端的 nonce。
	if s.Cache == nil {
		// 无缓存无法保证一次性语义，按运行时错误拒绝（fail closed）。
		return sdwanRuntimeErr("入网 nonce 缓存")
	}
	ok, err := s.Cache.SetNX(ctx, sdwanEnrollNonceKey+nonce, "1", sdwanEnrollNonceTTL)
	if err != nil {
		return errs.ErrInternal.WithErr(err)
	}
	if !ok {
		return errs.ErrEnrollSignature
	}
	return nil
}
