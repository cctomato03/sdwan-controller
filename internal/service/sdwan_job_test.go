package service

// WS3 周期维护任务测试：验证任务行幂等确保、处理器注册，
// 以及通过 RunJob 走完整分发链路时的跨租户过期/回收与宽限期跳过。

import (
	"context"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// newSDWANJobTestService 在节点测试夹具上补齐 sys_job / sys_job_log 表。
func newSDWANJobTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	svc, db := newSDWANNodeTestService(t)
	if err := db.AutoMigrate(&entity.Job{}, &entity.JobLog{}); err != nil {
		t.Fatalf("建任务表失败: %v", err)
	}
	return svc, db
}

// TestEnsureSDWANMaintenanceJob 验证任务行幂等创建与字段约定。
func TestEnsureSDWANMaintenanceJob(t *testing.T) {
	svc, db := newSDWANJobTestService(t)
	ctx := context.Background()
	svc.RegisterJobHandlers()

	if _, ok := JobHandlers[sdwanSessionMaintenanceHandler]; !ok {
		t.Fatalf("处理器 %s 未注册", sdwanSessionMaintenanceHandler)
	}

	for i := 0; i < 2; i++ {
		if err := svc.EnsureSDWANMaintenanceJob(ctx); err != nil {
			t.Fatalf("第 %d 次确保任务失败: %v", i+1, err)
		}
	}

	var rows []entity.Job
	if err := db.WithContext(ctx).Where("handler = ?", sdwanSessionMaintenanceHandler).Find(&rows).Error; err != nil {
		t.Fatalf("查询任务失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("期望幂等后仅 1 条任务，实际 %d", len(rows))
	}
	job := rows[0]
	if job.Status != 1 || job.JobType != 1 || job.Cron != sdwanSessionMaintenanceCron {
		t.Fatalf("任务字段异常: status=%d jobType=%d cron=%s", job.Status, job.JobType, job.Cron)
	}
	if job.TimeoutSec <= 0 || job.Params != "{}" {
		t.Fatalf("任务超时/参数异常: timeout=%d params=%s", job.TimeoutSec, job.Params)
	}
}

// TestSDWANSessionMaintenanceJob 验证任务按全租户过期并回收，且遵守存活宽限期。
func TestSDWANSessionMaintenanceJob(t *testing.T) {
	svc, db := newSDWANJobTestService(t)
	ctx := context.Background()
	now := time.Now().UTC()
	// 处理器表是包级全局变量，必须绑定到本测试的服务实例（各自独立的库）。
	svc.RegisterJobHandlers()

	rows := []entity.SDWANSession{
		// 租户 1：active 且已到期 -> 本轮先过期再回收。
		{TenantID: 1, NodeID: 11, Status: sdwanSessionStatusActive, StartedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute), SurvivalSec: 0},
		// 租户 2：已过期且过宽限 -> 跨租户回收，验证 tenantID=0。
		{TenantID: 2, NodeID: 21, Status: sdwanSessionStatusExpired, StartedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-time.Hour), SurvivalSec: 0},
		// 租户 1：已过期但宽限 2 小时未过 -> 仅保持 expired。
		{TenantID: 1, NodeID: 12, Status: sdwanSessionStatusExpired, StartedAt: now.Add(-time.Hour), ExpiresAt: now.Add(-time.Minute), SurvivalSec: 7200},
	}
	mustInsertSDWANSessions(t, db, rows)

	if err := svc.EnsureSDWANMaintenanceJob(ctx); err != nil {
		t.Fatalf("确保任务失败: %v", err)
	}
	var job entity.Job
	if err := db.WithContext(ctx).Where("handler = ?", sdwanSessionMaintenanceHandler).Take(&job).Error; err != nil {
		t.Fatalf("查询任务失败: %v", err)
	}

	if err := svc.RunJob(ctx, job.ID, "test"); err != nil {
		t.Fatalf("执行维护任务失败: %v", err)
	}

	statusOf := func(id uint64) string {
		var row entity.SDWANSession
		if err := db.WithContext(ctx).Where("id = ?", id).Take(&row).Error; err != nil {
			t.Fatalf("回读会话 %d 失败: %v", id, err)
		}
		return row.Status
	}
	if got := statusOf(rows[0].ID); got != sdwanSessionStatusReclaimed {
		t.Fatalf("到期 active 会话应被回收，实际 %s", got)
	}
	if got := statusOf(rows[1].ID); got != sdwanSessionStatusReclaimed {
		t.Fatalf("其他租户过期会话应被回收，实际 %s", got)
	}
	if got := statusOf(rows[2].ID); got != sdwanSessionStatusExpired {
		t.Fatalf("宽限期内的会话不应回收，实际 %s", got)
	}

	// 任务日志应落一条成功记录。
	var logs []entity.JobLog
	if err := db.WithContext(ctx).Where("job_id = ?", job.ID).Find(&logs).Error; err != nil {
		t.Fatalf("查询任务日志失败: %v", err)
	}
	if len(logs) != 1 || logs[0].Status != 1 {
		t.Fatalf("任务日志异常: %+v", logs)
	}
}
