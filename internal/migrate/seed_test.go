package migrate

import (
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

func newSeedTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "seed.db")
	db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		Logger:         glog.Default.LogMode(glog.Silent),
	})
	if err != nil {
		t.Fatalf("打开 SQLite 失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	if err := RunSQLite(db); err != nil {
		t.Fatalf("AutoMigrate 失败: %v", err)
	}
	return db
}

// TestRunSQLiteSeed 校验 SQLite 种子能在与产品一致的模型上完整执行，并写入菜单/权限/参数。
func TestRunSQLiteSeed(t *testing.T) {
	db := newSeedTestDB(t)

	// 模拟 ensureBaseData：内置角色使用雪花 ID（与 MySQL 种子里的 1/2 不同）。
	if err := db.Exec("INSERT INTO sys_role (id, name, code, sort, data_scope, status, is_builtin, tenant_id, deleted) VALUES (9001, '超级管理员', 'super_admin', 1, 1, 1, 1, 1, 0)").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("INSERT INTO sys_role (id, name, code, sort, data_scope, status, is_builtin, tenant_id, deleted) VALUES (9002, '普通用户', 'common', 2, 4, 1, 1, 1, 0)").Error; err != nil {
		t.Fatal(err)
	}

	if err := RunSQLiteSeed(db); err != nil {
		t.Fatalf("执行种子失败: %v", err)
	}

	var menus int64
	if err := db.Model(&entity.Menu{}).Count(&menus).Error; err != nil {
		t.Fatal(err)
	}
	if menus < 80 {
		t.Fatalf("种子后菜单数量过少: %d", menus)
	}

	for _, q := range []string{
		"SELECT COUNT(1) FROM sys_menu WHERE id = 3000 AND visible = 1",
		"SELECT COUNT(1) FROM sys_menu WHERE permission = 'sdwan:token:create'",
		"SELECT COUNT(1) FROM sys_config WHERE config_key = 'sys.login.slider' AND is_public = 1",
		"SELECT COUNT(1) FROM sys_site_config WHERE id = 1 AND login_sub_title <> ''",
		"SELECT COUNT(1) FROM sys_menu WHERE id = 2000 AND name_en = 'Dashboard'",
	} {
		var n int64
		if err := db.Raw(q).Scan(&n).Error; err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if n == 0 {
			t.Fatalf("种子数据缺失: %s", q)
		}
	}

	// 内置角色由 ensureBaseData 用雪花 ID 创建，种子里 role_menu 的 1/2 必须重映射到真实角色。
	var granted int64
	if err := db.Raw("SELECT COUNT(1) FROM sys_role_menu WHERE role_id = 9001 AND menu_id = 3000").Scan(&granted).Error; err != nil {
		t.Fatal(err)
	}
	if granted == 0 {
		t.Fatal("超级管理员角色（非 1 号）未获得 SDWAN 菜单授权")
	}

	var missing int64
	if err := db.Raw(`SELECT COUNT(1) FROM sys_menu m
		WHERE m.id >= 3000 AND m.status = 1 AND m.deleted = 0
		  AND NOT EXISTS (SELECT 1 FROM sys_role_menu rm WHERE rm.role_id = 9001 AND rm.menu_id = m.id)`).Scan(&missing).Error; err != nil {
		t.Fatal(err)
	}
	if missing > 0 {
		t.Fatalf("有 %d 条 SDWAN 菜单未授权给超管角色", missing)
	}
}

// TestRunSQLiteSeedIdempotent 校验版本表生效：重复启动不会重复写入。
func TestRunSQLiteSeedIdempotent(t *testing.T) {
	db := newSeedTestDB(t)
	if err := RunSQLiteSeed(db); err != nil {
		t.Fatalf("首次执行种子失败: %v", err)
	}
	var first int64
	if err := db.Model(&entity.Menu{}).Count(&first).Error; err != nil {
		t.Fatal(err)
	}
	if err := RunSQLiteSeed(db); err != nil {
		t.Fatalf("重复执行种子失败: %v", err)
	}
	var second int64
	if err := db.Model(&entity.Menu{}).Count(&second).Error; err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("重复执行种子造成重复写入: first=%d second=%d", first, second)
	}
}
