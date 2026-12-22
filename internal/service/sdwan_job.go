package service

// 本文件提供 SDWAN 的周期维护任务：
//   - 会话过期：把到期的 active 会话标记为 expired；
//   - 会话回收：超过存活宽限期的 expired 会话释放虚拟 IP 并标记 reclaimed；
//   - 授权回收（指标 31/47）：把到期（valid_to<=now）的临时授权/逃生授权
//     自动标记为 expired 并记录回收时间，无需人工点击“回收”。
//
// 任务通过既有 sys_job / scheduler 体系调度：启动时幂等确保任务行存在，
// 之后由调度器按 cron 触发 RunJob -> JobHandlers[handler]。
// 服务方法与策略引擎方法都支持 tenantID=0（全租户），因此无需在任务里枚举租户。

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/pkg/errs"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

const (
	// sdwanSessionMaintenanceHandler 内置任务处理器名，同时作为幂等 ensure 的键。
	sdwanSessionMaintenanceHandler = "sdwanSessionMaintenance"
	// sdwanSessionMaintenanceCron 每分钟执行一次：过期判定粒度足够细，
	// 同时避免高频空转（无到期会话时两条 UPDATE/SELECT 均为空操作）。
	sdwanSessionMaintenanceCron = "0 * * * * *"

	// sdwanGrantReclaimHandler 授权回收任务处理器名（指标 31/47）。
	sdwanGrantReclaimHandler = "sdwanGrantReclaim"
	// sdwanGrantReclaimCron 每分钟执行一次：授权到期判定精度为分钟级，
	// 与 MinGrantValidity 的最小有效粒度一致，避免无效空转。
	sdwanGrantReclaimCron = "0 * * * * *"
)

// jobSDWANSessionMaintenance 周期任务入口：先过期、再回收，最后顺带回收到期授权。
// 过期失败直接返回错误；回收失败保留已完成的计数并返回错误，
// 便于 sys_job_log 同时记录进度与失败原因。
//
// 授权回收（指标 31/47）在此同事务内顺带执行：即便独立回收任务被管理员
// 停用，会话维护任务仍能兜底把到期授权标记为 expired，保证“无需人工干预”。
func (s *Service) jobSDWANSessionMaintenance(ctx context.Context, _ map[string]any) (string, error) {
	// IPAM 为 nil 表示控制器未启用 SDWAN（bootstrap 仅在启用时构造）。
	if s.IPAM == nil {
		return "SDWAN 未启用，跳过会话维护", nil
	}
	expired, err := s.ExpireSDWANSessions(ctx, 0)
	if err != nil {
		return "", fmt.Errorf("过期 SDWAN 会话失败: %w", err)
	}
	reclaimed, err := s.ReclaimSDWANSessions(ctx, 0)
	summary := fmt.Sprintf("SDWAN 会话维护完成：过期 %d 条，回收 %d 条", expired, reclaimed)
	if err != nil {
		return summary, fmt.Errorf("回收 SDWAN 会话失败: %w", err)
	}
	// 顺带回收到期授权；失败仅记录在摘要里，不覆盖会话回收的成功结果。
	if n, gerr := s.reclaimExpiredGrants(ctx); gerr != nil {
		return summary + fmt.Sprintf("；授权回收失败: %v", gerr), gerr
	} else {
		summary += fmt.Sprintf("，回收到期授权 %d 条", n)
	}
	return summary, nil
}

// reclaimExpiredGrants 调用策略引擎把到期授权标记为 expired（全租户）。
// 引擎未初始化（未启用 SDWAN）时为空操作。
func (s *Service) reclaimExpiredGrants(ctx context.Context) (int64, error) {
	if s.Policy == nil {
		return 0, nil
	}
	return s.Policy.ReclaimExpired(ctx, time.Now().UTC())
}

// jobSDWANGrantReclaim 独立授权回收任务入口（指标 31/47）。
// 仅做授权回收，与会话维护解耦，便于单独调整 cron 或独立观测。
func (s *Service) jobSDWANGrantReclaim(ctx context.Context, _ map[string]any) (string, error) {
	if s.Policy == nil {
		return "SDWAN 策略引擎未启用，跳过授权回收", nil
	}
	n, err := s.reclaimExpiredGrants(ctx)
	if err != nil {
		return "", fmt.Errorf("回收到期授权失败: %w", err)
	}
	return fmt.Sprintf("SDWAN 授权回收完成：回收到期授权 %d 条", n), nil
}

// EnsureSDWANMaintenanceJob 幂等确保会话维护任务行存在。
//
// SQLite 模式只做 AutoMigrate、不执行 seed SQL，因此不能只靠迁移写入该任务；
// 按 handler 查询后按需创建，使 MySQL 与 SQLite 行为一致。
// 已存在的任务不改写（尊重管理员对 cron/启停的调整）。
func (s *Service) EnsureSDWANMaintenanceJob(ctx context.Context) error {
	if s.IPAM == nil {
		return nil
	}
	db := s.Repo.DB.WithContext(ctx)

	var existing entity.Job
	err := db.Where("handler = ?", sdwanSessionMaintenanceHandler).Take(&existing).Error
	if err == nil {
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return errs.ErrDB.WithErr(err)
	}

	job := &entity.Job{
		Base:       entity.Base{ID: id.Next()},
		Name:       "SDWAN 会话过期与回收",
		Handler:    sdwanSessionMaintenanceHandler,
		JobType:    1, // 内置处理器
		Cron:       sdwanSessionMaintenanceCron,
		Params:     "{}",
		Concurrent: 1, // 允许并发标记；调度器本身用 SkipIfStillRunning 防堆叠
		TimeoutSec: 300,
		RetryTimes: 1,
		Status:     1, // 生产可用：默认启用，无需人工干预
	}
	job.Remark = "系统内置任务：标记过期会话并回收超过存活宽限期的会话与虚拟 IP，请勿删除"
	if err := db.Create(job).Error; err != nil {
		// 多实例同时启动时会竞争插入；若记录已被其他实例写入则视为成功。
		var again entity.Job
		if e := db.Where("handler = ?", sdwanSessionMaintenanceHandler).Take(&again).Error; e == nil {
			return nil
		}
		return errs.ErrDB.WithErr(err)
	}
	return nil
}

// EnsureSDWANGrantReclaimJob 幂等确保“到期授权自动回收”任务行存在（指标 31/47）。
//
// 与会话维护任务的差别：它只调用策略引擎的 ReclaimExpired，不触碰会话/IPAM，
// 便于单独观测“策略到期后自动回收”链路。引擎未启用时为空操作。
func (s *Service) EnsureSDWANGrantReclaimJob(ctx context.Context) error {
	if s.Policy == nil {
		return nil
	}
	db := s.Repo.DB.WithContext(ctx)

	var existing entity.Job
	err := db.Where("handler = ?", sdwanGrantReclaimHandler).Take(&existing).Error
	if err == nil {
		return nil // 已存在：尊重管理员对 cron/启停的调整
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return errs.ErrDB.WithErr(err)
	}

	job := &entity.Job{
		Base:       entity.Base{ID: id.Next()},
		Name:       "SDWAN 到期授权自动回收",
		Handler:    sdwanGrantReclaimHandler,
		JobType:    1, // 内置处理器
		Cron:       sdwanGrantReclaimCron,
		Params:     "{}",
		Concurrent: 1,
		TimeoutSec: 300,
		RetryTimes: 1,
		Status:     1, // 生产可用：默认启用，无需人工干预
	}
	job.Remark = "系统内置任务：把到期（valid_to<=now）的临时授权与逃生授权自动标记为 expired，指标 31/47，请勿删除"
	if err := db.Create(job).Error; err != nil {
		var again entity.Job
		if e := db.Where("handler = ?", sdwanGrantReclaimHandler).Take(&again).Error; e == nil {
			return nil
		}
		return errs.ErrDB.WithErr(err)
	}
	return nil
}
