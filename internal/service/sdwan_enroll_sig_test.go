package service

import (
	"context"
	"net/http"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/pkg/cache"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// 本文件覆盖公开入网接口的 HMAC 签名与防重放（sdwan_enroll_sig.go）。
//
// 重点验证安全边界：
//   - 开关关闭时既有（未签名）调用完全放行；
//   - 开关开启后缺签名 / 时间戳过期 / 签名错误 / nonce 重放统一返回 70113；
//   - 签名正确且 nonce 首次使用方可进入业务逻辑；
//   - 错误签名不消耗 nonce，重试正确签名仍可成功。

// newSDWANEnrollSigTestService 构造开启签名开关、带进程内缓存的测试服务。
// 服务层测试模板默认不建 Cache，签名校验 fail closed，这里必须显式注入。
func newSDWANEnrollSigTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	svc, db := newSDWANNodeTestService(t)
	svc.Cfg.SDWAN.Controller.RequireEnrollSignature = true
	svc.Cache = cache.New(nil, "")
	return svc, db
}

// signSDWANEnrollTest 按控制器 canonical 生成测试签名。
func signSDWANEnrollTest(path, token, sn string, ts int64, nonce string) (int64, string, string) {
	canonical := sdwanEnrollCanonical(http.MethodPost, path, ts, nonce, token, sn)
	return ts, nonce, sdwanEnrollSign(token, canonical)
}

func TestSDWANEnrollSignatureDisabledPassesUnsigned(t *testing.T) {
	svc, _ := newSDWANNodeTestService(t)
	// 默认开关关闭：即使三个签名字段全空也必须放行，保证既有 Agent 兼容。
	if err := svc.verifySDWANEnrollSignature(
		context.Background(), "plain-token", http.MethodPost, sdwanEnrollPathSubmit,
		0, "", "", "SN-UNSIGNED",
	); err != nil {
		t.Fatalf("开关关闭时应放行未签名请求，实际: %v", err)
	}
}

func TestSDWANEnrollSignatureValidation(t *testing.T) {
	svc, _ := newSDWANEnrollSigTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	token := mustIssueSDWANEnrollToken(t, svc, p, nil, 5)
	plain := token.PlainToken
	sn := "SN-SIG-STATUS"
	now := time.Now().Unix()

	// 1) 缺签名：拒绝。
	_, err := svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{Token: plain, SN: sn})
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)

	// 2) 时间戳超出 ±5 分钟：拒绝。
	ts, nonce, sig := signSDWANEnrollTest(sdwanEnrollPathStatus, plain, sn, now-600, "nonce-expired-1")
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{
		Token: plain, SN: sn, Timestamp: ts, Nonce: nonce, Signature: sig,
	})
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)

	// 3) 签名错误：用其它令牌作密钥，拒绝。
	_, badNonce, badSig := signSDWANEnrollTest(sdwanEnrollPathStatus, plain, sn, now, "nonce-bad-1")
	otherCanonical := sdwanEnrollCanonical(http.MethodPost, sdwanEnrollPathStatus, now, badNonce, "other-key", sn)
	badSig = sdwanEnrollSign("other-key", otherCanonical)
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{
		Token: plain, SN: sn, Timestamp: now, Nonce: badNonce, Signature: badSig,
	})
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)

	// 4) 跨接口复用：submit 路径签名用于 status 入口，拒绝。
	ts, nonce, sig = signSDWANEnrollTest(sdwanEnrollPathSubmit, plain, sn, now, "nonce-cross-path")
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{
		Token: plain, SN: sn, Timestamp: ts, Nonce: nonce, Signature: sig,
	})
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)

	// 5) 错误签名不消耗 nonce：同一 nonce 用正确签名重试应通过签名校验。
	// 当前尚无入网记录，所以业务层返回 70110（令牌/记录无效），而非 70113。
	nonceReuse := "nonce-retry-ok-1"
	ts = now
	_, _, goodSig := signSDWANEnrollTest(sdwanEnrollPathStatus, plain, sn, ts, nonceReuse)
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{
		Token: plain, SN: sn, Timestamp: ts, Nonce: nonceReuse, Signature: "deadbeef",
	})
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{
		Token: plain, SN: sn, Timestamp: ts, Nonce: nonceReuse, Signature: goodSig,
	})
	requireSDWANCode(t, err, errs.ErrEnrollTokenInvalid.Code)

	// 6) 重放同一签名（nonce 已被占用）：拒绝。
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{
		Token: plain, SN: sn, Timestamp: ts, Nonce: nonceReuse, Signature: goodSig,
	})
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)
}

func TestSDWANEnrollSignatureSubmitAndClaimWiring(t *testing.T) {
	svc, _ := newSDWANEnrollSigTestService(t)
	ctx := context.Background()
	p := sdwanTestPrincipal(1)

	token := mustIssueSDWANEnrollToken(t, svc, p, nil, 1)
	plain := token.PlainToken
	sn := "SN-SIG-SUBMIT"
	now := time.Now().Unix()

	// 未签名提交：拒绝。
	_, err := svc.SubmitSDWANEnrollment(ctx, &SDWANEnrollmentSubmitReq{
		Token: plain, SN: sn, Hostname: "host-sig", Arch: "x86_64", OS: "ubuntu",
	}, "10.0.0.1")
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)

	// 正确签名提交：成功进入入网流程。
	ts, nonce, sig := signSDWANEnrollTest(sdwanEnrollPathSubmit, plain, sn, now, "nonce-submit-ok")
	res, err := svc.SubmitSDWANEnrollment(ctx, &SDWANEnrollmentSubmitReq{
		Token: plain, SN: sn, Hostname: "host-sig", Arch: "x86_64", OS: "ubuntu",
		Timestamp: ts, Nonce: nonce, Signature: sig,
	}, "10.0.0.1")
	if err != nil {
		t.Fatalf("签名正确的入网提交应成功，实际: %v", err)
	}
	if res.Enrollment == nil || res.Enrollment.Stage != "requested" {
		t.Fatalf("提交后入网阶段异常: %+v", res.Enrollment)
	}

	// 状态接口：签名错误 / 正确均覆盖。
	_, err = svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{Token: plain, SN: sn})
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)

	ts, nonce, sig = signSDWANEnrollTest(sdwanEnrollPathStatus, plain, sn, now, "nonce-status-ok")
	status, err := svc.SDWANEnrollStatus(ctx, &SDWANEnrollStatusReq{
		Token: plain, SN: sn, Timestamp: ts, Nonce: nonce, Signature: sig,
	})
	if err != nil {
		t.Fatalf("签名正确的状态查询应成功，实际: %v", err)
	}
	if status.Stage != "requested" {
		t.Fatalf("期望阶段 requested，实际 %q", status.Stage)
	}

	// 领取接口：缺签名拒绝；签名正确但未就绪返回 70112（证明签名已通过）。
	_, err = svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{Token: plain, SN: sn}, "10.0.0.9")
	requireSDWANCode(t, err, errs.ErrEnrollSignature.Code)

	ts, nonce, sig = signSDWANEnrollTest(sdwanEnrollPathClaim, plain, sn, now, "nonce-claim-ok")
	_, err = svc.ClaimSDWANEnrollment(ctx, &SDWANEnrollClaimReq{
		Token: plain, SN: sn, Timestamp: ts, Nonce: nonce, Signature: sig,
	}, "10.0.0.9")
	requireSDWANCode(t, err, errs.ErrEnrollNotReady.Code)
}
