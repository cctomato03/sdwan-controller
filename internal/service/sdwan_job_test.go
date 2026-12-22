package service

// WS3 周期维护任务测试：验证任务行幂等确保、处理器注册，
// 以及通过 RunJob 走完整分发链路时的跨租户过期/回收与宽限期跳过。

import (
	"context"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/sdwan/policy"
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

// newSDWANGrantJobTestService 在策略测试夹具上补齐 sys_job / sys_job_log 表，
// 并绑定策略引擎（授权回收需要）。
func newSDWANGrantJobTestService(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	svc, db := newSDWANPolicyTestService(t)
	if err := db.AutoMigrate(&entity.Job{}, &entity.JobLog{}); err != nil {
		t.Fatalf("建任务表失败: %v", err)
	}
	svc.Policy = policy.New(db)
	if err := svc.Policy.Reload(context.Background()); err != nil {
		t.Fatalf("加载策略快照失败: %v", err)
	}
	return svc, db
}

// TestEnsureSDWANGrantReclaimJob 验证授权回收任务行幂等创建、字段约定与处理器注册（指标 31/47）。
func TestEnsureSDWANGrantReclaimJob(t *testing.T) {
	svc, db := newSDWANGrantJobTestService(t)
	ctx := context.Background()
	svc.RegisterJobHandlers()

	if _, ok := JobHandlers[sdwanGrantReclaimHandler]; !ok {
		t.Fatalf("处理器 %s 未注册", sdwanGrantReclaimHandler)
	}
	for i := 0; i < 2; i++ {
		if err := svc.EnsureSDWANGrantReclaimJob(ctx); err != nil {
			t.Fatalf("第 %d 次确保授权回收任务失败: %v", i+1, err)
		}
	}
	var rows []entity.Job
	if err := db.WithContext(ctx).Where("handler = ?", sdwanGrantReclaimHandler).Find(&rows).Error; err != nil {
		t.Fatalf("查询任务失败: %v", err)
	}
	if len(rows) != 1 {
		t.Fatalf("期望幂等后仅 1 条授权回收任务，实际 %d", len(rows))
	}
	job := rows[0]
	if job.Status != 1 || job.JobType != 1 || job.Cron != sdwanGrantReclaimCron {
		t.Fatalf("授权回收任务字段异常: status=%d jobType=%d cron=%s", job.Status, job.JobType, job.Cron)
	}
}

// TestSDWANGrantReclaimJob 验证到期授权被自动回收为 expired、未到期保持 active（指标 31/47）。
func TestSDWANGrantReclaimJob(t *testing.T) {
	svc, db := newSDWANGrantJobTestService(t)
	ctx := context.Background()
	now := time.Now().UTC()
	svc.RegisterJobHandlers()

	grants := []entity.SDWANTempGrant{
		// 已到期 -> 应被回收。
		{Base: entity.Base{ID: 7001}, TenantID: 1, Name: "已到期临时授权", Status: "active", ValidFrom: now.Add(-2 * time.Hour), ValidTo: now.Add(-time.Minute)},
		// 未到期 -> 应保持 active。
		{Base: entity.Base{ID: 7002}, TenantID: 1, Name: "未到期临时授权", Status: "active", ValidFrom: now.Add(-time.Minute), ValidTo: now.Add(time.Hour)},
	}
	for i := range grants {
		if err := db.WithContext(ctx).Create(&grants[i]).Error; err != nil {
			t.Fatalf("插入临时授权失败: %v", err)
		}
	}
	escapes := []entity.SDWANEscapeGrant{
		// 逃生授权同样到期 -> 应被回收（覆盖 #47）。
		{Base: entity.Base{ID: 7101}, TenantID: 1, Reason: "已到期逃生授权", Status: "active", ValidFrom: now.Add(-2 * time.Hour), ValidTo: now.Add(-time.Minute)},
	}
	for i := range escapes {
		if err := db.WithContext(ctx).Create(&escapes[i]).Error; err != nil {
			t.Fatalf("插入逃生授权失败: %v", err)
		}
	}

	if err := svc.EnsureSDWANGrantReclaimJob(ctx); err != nil {
		t.Fatalf("确保授权回收任务失败: %v", err)
	}
	var job entity.Job
	if err := db.WithContext(ctx).Where("handler = ?", sdwanGrantReclaimHandler).Take(&job).Error; err != nil {
		t.Fatalf("查询授权回收任务失败: %v", err)
	}
	if err := svc.RunJob(ctx, job.ID, "test"); err != nil {
		t.Fatalf("执行授权回收任务失败: %v", err)
	}

	tempStatus := func(idx int) string {
		var row entity.SDWANTempGrant
		if err := db.WithContext(ctx).Where("id = ?", grants[idx].ID).Take(&row).Error; err != nil {
			t.Fatalf("回读临时授权失败: %v", err)
		}
		return row.Status
	}
	if got := tempStatus(0); got != "expired" {
		t.Fatalf("到期临时授权应被回收为 expired，实际 %s", got)
	}
	if got := tempStatus(1); got != "active" {
		t.Fatalf("未到期临时授权应保持 active，实际 %s", got)
	}
	var esc entity.SDWANEscapeGrant
	if err := db.WithContext(ctx).Where("id = ?", escapes[0].ID).Take(&esc).Error; err != nil {
		t.Fatalf("回读逃生授权失败: %v", err)
	}
	if esc.Status != "expired" {
		t.Fatalf("到期逃生授权应被回收为 expired，实际 %s", esc.Status)
	}
}
