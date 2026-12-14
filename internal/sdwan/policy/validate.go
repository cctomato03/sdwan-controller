package policy

import (
	"fmt"
	"strings"
	"time"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
)

// ValidatePolicy 在落库前校验策略能否被引擎安全编译。
//
// buildSnapshot 对编译失败的策略不会跳过就算了：它会把该租户标记为 broken 并整体
// fail-closed（该租户全部拒绝）。因此策略写路径必须先调用本函数，不能依赖 Reload
// 的告警兜底。
//
// 只有 acl/domain/abac 参与访问决策，会走完整编译；relay/route/nat 由路径与出口
// 子系统使用，buildSnapshot 直接跳过，不会影响租户决策，这里只校验类型合法。
func ValidatePolicy(p entity.SDWANPolicy) error {
	kind := normalizeKind(p.Kind)
	switch kind {
	case KindACL, KindDomain, KindABAC:
		if _, err := compilePolicy(p, time.Now()); err != nil {
			return errs.Invalid("策略校验失败：" + err.Error())
		}
		return nil
	case KindRelay, KindRoute, KindNAT:
		return nil
	default:
		return errs.Invalid(fmt.Sprintf("策略类型非法: %q（可选 acl/domain/abac/relay/route/nat）", p.Kind))
	}
}

// ValidateSecurityDomain 校验安全域字段。
//
// 安全域会被编译进快照并参与默认动作回退，非法值同样会污染决策（默认动作无法识别时
// 按 deny 处理），因此在写路径前置校验。
func ValidateSecurityDomain(d entity.SDWANSecurityDomain) error {
	if strings.TrimSpace(d.Name) == "" {
		return errs.Invalid("安全域名称不能为空")
	}
	if len(strings.TrimSpace(d.Name)) > 128 {
		return errs.Invalid("安全域名称长度不能超过 128")
	}
	if strings.TrimSpace(d.Code) == "" {
		return errs.Invalid("安全域编码不能为空")
	}
	if len(strings.TrimSpace(d.Code)) > 64 {
		return errs.Invalid("安全域编码长度不能超过 64")
	}
	switch normalizeAction(d.DefaultAction) {
	case "", DefaultAllow, DefaultDeny:
	default:
		return errs.Invalid("安全域默认动作仅支持 allow 或 deny")
	}
	if len(d.Description) > 512 {
		return errs.Invalid("安全域描述长度不能超过 512")
	}
	return nil
}
