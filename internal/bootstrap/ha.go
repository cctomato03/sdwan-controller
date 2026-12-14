package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/logger"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/service"
)

// runSDWANHALeader 双活领导租约守护（指标 35/36）。
//
// 启动后按 region_id（区域编码）抢占租约，成功后每 TTL/3 续约；
// 失去租约立即降级（停止跨控制器同步推送），由备控在租约过期后接管。
// 租约本身由 sdwan_ha_lease 的唯一键与条件更新保证并发唯一。
func runSDWANHALeader(ctx context.Context, svc *service.Service, cfg *config.Config) {
	tenantID := cfg.Tenant.DefaultID
	if tenantID == 0 {
		tenantID = 1
	}
	// 区域可能在本实例启动后才创建（例如先起控制器、再初始化区域），
	// 因此未找到时周期重试，而不是永久放弃。
	var region entity.SDWANRegion
	for {
		err := svc.Repo.DB.WithContext(ctx).
			Where("tenant_id = ? AND code = ? AND status = 1", tenantID, cfg.SDWAN.RegionID).
			Take(&region).Error
		if err == nil {
			break
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			logger.S().Warnw("HA 查询区域失败，稍后重试", "err", err)
		} else {
			logger.S().Warnw("HA 已启用但尚未找到对应区域，等待创建",
				"regionCode", cfg.SDWAN.RegionID)
		}
		svc.SetSDWANLeader(false)
		sleepCtx(ctx, 5*time.Second)
		if ctx.Err() != nil {
			return
		}
	}

	holder := cfg.SDWAN.Controller.HA.Holder
	if holder == "" {
		host, _ := os.Hostname()
		holder = fmt.Sprintf("%s:%d", host, cfg.App.Port)
	}
	ttl := cfg.SDWAN.Controller.HA.TTL
	if ttl <= 0 {
		ttl = 15 * time.Second
	}
	logger.S().Infow("SDWAN HA 领导租约守护已启动",
		"regionId", region.ID, "regionCode", region.Code, "holder", holder, "ttl", ttl.String())

	svc.SetSDWANLeader(false)
	var token string
	defer func() {
		if token != "" {
			rctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = svc.ReleaseSDWANHALeadership(rctx, region.ID, token)
		}
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		lease, ok, err := svc.AcquireSDWANHALeadership(ctx, region.ID, holder, ttl)
		if err != nil {
			logger.S().Warnw("抢占领导租约失败，重试", "err", err)
			svc.SetSDWANLeader(false)
			sleepCtx(ctx, 2*time.Second)
			continue
		}
		if !ok {
			svc.SetSDWANLeader(false)
			sleepCtx(ctx, 2*time.Second)
			continue
		}
		token = lease.Token
		svc.SetSDWANLeader(true)
		logger.S().Infow("已获得 SDWAN 领导租约", "regionId", region.ID, "expiresAt", lease.ExpiresAt)

		// 续约直到失败或退出。
		ticker := time.NewTicker(ttl / 3)
		renewed := true
		for renewed {
			select {
			case <-ctx.Done():
				ticker.Stop()
				return
			case <-ticker.C:
				next, ok, err := svc.ExtendSDWANHALeadership(ctx, region.ID, holder, token, ttl)
				if err != nil {
					logger.S().Warnw("续约领导租约失败，转入备控", "err", err)
					renewed = false
					break
				}
				if !ok || next == nil {
					logger.S().Warnw("领导租约已丢失，转入备控", "regionId", region.ID)
					renewed = false
					break
				}
			}
		}
		ticker.Stop()
		svc.SetSDWANLeader(false)
		token = ""
		sleepCtx(ctx, 2*time.Second)
	}
}

func sleepCtx(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
