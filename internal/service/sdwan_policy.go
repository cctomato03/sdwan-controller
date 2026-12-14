package service

import (
	"context"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/logger"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// reloadSDWANPolicy 在策略相关写入提交后尽力刷新快照。
// 失败只记日志：引擎每 2 秒的周期刷新会兜底。
// 使用脱离请求取消的上下文，避免客户端断开导致刷新被取消。
func (s *Service) reloadSDWANPolicy(ctx context.Context) {
	if s.Policy == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.Policy.Reload(rctx); err != nil {
		logger.S().Warnw("SDWAN 策略快照刷新失败，等待周期刷新兜底", "err", err)
	}
}

// bumpSDWANPolicyConfigVersions 在策略写入后递增受影响网络下所有活跃绑定的
// config_version，使 Agent 在下一次心跳时拉取新配置（含策略编译出的数据面
// 防火墙规则），实现「策略 ≤5 秒生效」的数据面闭环（指标 19/26/30）。
//
// networkIDsRaw 为策略上的逗号分隔网络 ID；为空 / * / any 表示对所有网络生效，
// 此时按租户推进全部活跃绑定。失败只记日志，不阻断策略写入（下次写或重新审批
// 仍会推进版本）。
func (s *Service) bumpSDWANPolicyConfigVersions(ctx context.Context, tenantID uint64, networkIDsRaw string) {
	bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()

	tx := s.Repo.DB.WithContext(bctx).Model(&entity.SDWANNodeNetwork{}).
		Where("tenant_id = ? AND status IN ?", tenantID, []string{"active", "joining"})
	raw := strings.TrimSpace(networkIDsRaw)
	if raw != "" && raw != "*" && !strings.EqualFold(raw, "any") {
		ids := make([]uint64, 0, 4)
		for _, part := range strings.Split(raw, ",") {
			if v, err := strconv.ParseUint(strings.TrimSpace(part), 10, 64); err == nil && v > 0 {
				ids = append(ids, v)
			}
		}
		if len(ids) == 0 {
			return
		}
		tx = tx.Where("network_id IN ?", ids)
	}
	if err := tx.Updates(map[string]any{
		"config_version": gorm.Expr("config_version + 1"),
		"update_time":    time.Now(),
	}).Error; err != nil {
		logger.S().Warnw("SDWAN 策略变更推进节点配置版本失败", "err", err)
	}
}
