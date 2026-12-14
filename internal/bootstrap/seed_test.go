package bootstrap

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/migrate"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/repository"
	"github.com/cctomato03/sdwan-controller/pkg/cache"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// 覆盖 SQLite 开箱部署的基础数据初始化：默认租户/根部门/内置角色必须幂等存在，
// 否则登录会因 sys_tenant 缺失而返回 20011（租户已停用或不存在）。

func newSeedTestRepo(t *testing.T) (*repository.Repo, *config.Config) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seed.db")
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         glog.Default.LogMode(glog.Silent),
	})
	if err != nil {
		t.Fatalf("打开测试数据库失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil {
			_ = sqlDB.Close()
		}
	})
	if err := migrate.RunSQLite(db); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	cfg := &config.Config{Tenant: config.Tenant{DefaultID: 1}}
	cfg.App.AdminPassword = "Admin@123456"
	return repository.New(db, cache.New(nil, ""), cfg), cfg
}

func TestEnsureBaseDataIdempotent(t *testing.T) {
	if err := id.Init(1); err != nil {
		t.Fatalf("初始化 ID 生成器失败: %v", err)
	}
	repo, cfg := newSeedTestRepo(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		if err := ensureBaseData(ctx, cfg, repo); err != nil {
			t.Fatalf("第 %d 次初始化基础数据失败: %v", i+1, err)
		}
	}

	var tenant entity.Tenant
	if err := repo.DB.Where("id = ?", 1).First(&tenant).Error; err != nil {
		t.Fatalf("默认租户不存在: %v", err)
	}
	if tenant.Status != 1 || tenant.Code != "default" {
		t.Fatalf("默认租户状态异常: %+v", tenant)
	}

	var deptCount int64
	if err := repo.DB.Model(&entity.Dept{}).Where("tenant_id = ? AND parent_id = 0", 1).Count(&deptCount).Error; err != nil {
		t.Fatalf("统计部门失败: %v", err)
	}
	if deptCount != 1 {
		t.Fatalf("根部门应恰好 1 个，实际 %d", deptCount)
	}

	var roleCount int64
	if err := repo.DB.Model(&entity.Role{}).Where("tenant_id = ?", 1).Count(&roleCount).Error; err != nil {
		t.Fatalf("统计角色失败: %v", err)
	}
	if roleCount != 2 {
		t.Fatalf("内置角色应恰好 2 个，实际 %d", roleCount)
	}

	var superRole entity.Role
	if err := repo.DB.Where("code = ?", "super_admin").First(&superRole).Error; err != nil {
		t.Fatalf("内置超管角色不存在: %v", err)
	}
	if superRole.DataScope != entity.DataScopeAll {
		t.Fatalf("超管角色数据范围异常: %d", superRole.DataScope)
	}
}

func TestEnsureAdminAfterBaseData(t *testing.T) {
	if err := id.Init(1); err != nil {
		t.Fatalf("初始化 ID 生成器失败: %v", err)
	}
	repo, cfg := newSeedTestRepo(t)
	ctx := context.Background()

	if err := ensureBaseData(ctx, cfg, repo); err != nil {
		t.Fatalf("初始化基础数据失败: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := ensureAdmin(ctx, cfg, repo, nil); err != nil {
			t.Fatalf("第 %d 次初始化管理员失败: %v", i+1, err)
		}
	}

	var count int64
	if err := repo.DB.Model(&entity.User{}).Where("username = ?", "admin").Count(&count).Error; err != nil {
		t.Fatalf("统计管理员失败: %v", err)
	}
	var admin entity.User
	if err := repo.DB.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("管理员不存在: %v", err)
	}
	if count != 1 || admin.TenantID != 1 || !admin.IsSuper {
		t.Fatalf("管理员数据异常: count=%d user=%+v", count, admin)
	}
	if admin.DeptID == 0 {
		t.Fatal("管理员部门未绑定")
	}
	var root entity.Dept
	if err := repo.DB.Where("id = ? AND tenant_id = ?", admin.DeptID, 1).First(&root).Error; err != nil {
		t.Fatalf("管理员绑定的部门不存在: %v", err)
	}

	var bindCount int64
	if err := repo.DB.Model(&entity.UserRole{}).Where("user_id = ?", admin.ID).Count(&bindCount).Error; err != nil {
		t.Fatalf("统计角色绑定失败: %v", err)
	}
	if bindCount != 1 {
		t.Fatalf("管理员应绑定 1 个内置角色，实际 %d", bindCount)
	}
}
