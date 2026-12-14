package bootstrap

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/internal/config"
	"github.com/cctomato03/sdwan-controller/internal/logger"
	"github.com/cctomato03/sdwan-controller/internal/model/entity"
	"github.com/cctomato03/sdwan-controller/internal/repository"
	"github.com/cctomato03/sdwan-controller/pkg/crypto"
	"github.com/cctomato03/sdwan-controller/pkg/id"
)

// ensureBaseData 确保系统运行所必需的基础数据存在（默认租户、根部门、内置角色）。
// SQLite 模式不执行 migrations/*.sql（MySQL 专有语法），这里用 GORM 幂等补齐，保证开箱即可登录；
// MySQL 模式下这些记录通常已由 000002_seed_data 脚本写入，此函数为无操作。
func ensureBaseData(ctx context.Context, cfg *config.Config, repo *repository.Repo) error {
	db := repo.DB.WithContext(ctx)
	tenantID := cfg.Tenant.DefaultID
	if tenantID == 0 {
		tenantID = 1
	}

	var tenant entity.Tenant
	err := db.Unscoped().Where("id = ?", tenantID).First(&tenant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		t := &entity.Tenant{
			Base:        entity.Base{ID: tenantID, Remark: "系统初始化创建"},
			Name:        "平台默认租户",
			Code:        "default",
			ContactName: "管理员",
			Status:      1,
		}
		if err := db.Create(t).Error; err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	var dept entity.Dept
	err = db.Unscoped().Where("tenant_id = ? AND parent_id = 0", tenantID).
		Order("id ASC").First(&dept).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		d := &entity.Dept{
			Base:      entity.Base{ID: id.Next(), Remark: "系统初始化创建"},
			ParentID:  0,
			Ancestors: "0",
			Name:      "总公司",
			Code:      "HQ",
			Leader:    "管理员",
			Sort:      1,
			Status:    1,
			TenantID:  tenantID,
		}
		if err := db.Create(d).Error; err != nil {
			return err
		}
	} else if err != nil {
		return err
	}

	roles := []entity.Role{
		{Base: entity.Base{Remark: "内置角色，拥有全部权限"}, Name: "超级管理员", Code: "super_admin", Sort: 1, DataScope: entity.DataScopeAll, Status: 1, IsBuiltin: true},
		{Base: entity.Base{Remark: "仅本人数据"}, Name: "普通用户", Code: "common", Sort: 2, DataScope: entity.DataScopeSelf, Status: 1, IsBuiltin: true},
	}
	for i := range roles {
		var count int64
		if err := db.Unscoped().Model(&entity.Role{}).
			Where("code = ? AND tenant_id = ?", roles[i].Code, tenantID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			continue
		}
		roles[i].ID = id.Next()
		roles[i].TenantID = tenantID
		if err := db.Create(&roles[i]).Error; err != nil {
			return err
		}
	}
	return nil
}

// ensureAdmin 首次启动时创建超级管理员账号。
// 密码优先级：环境变量 APP__APP__ADMIN_PASSWORD > configs 中的 app.admin_password > 随机生成（打印到日志）。
func ensureAdmin(ctx context.Context, cfg *config.Config, repo *repository.Repo, _ any) error {
	var count int64
	if err := repo.DB.WithContext(ctx).Model(&entity.User{}).Where("username = ?", "admin").Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	password := cfg.App.AdminPassword
	generated := false
	if password == "" {
		password = crypto.RandomPassword(12)
		generated = true
	}
	hash, err := crypto.HashPassword(password)
	if err != nil {
		return err
	}

	now := time.Now()
	tenantID := cfg.Tenant.DefaultID
	if tenantID == 0 {
		tenantID = 1
	}

	// 取租户根部门
	var dept entity.Dept
	deptID := uint64(1)
	if err := repo.DB.WithContext(ctx).Where("tenant_id = ? AND parent_id = 0", tenantID).
		Order("id ASC").First(&dept).Error; err == nil {
		deptID = dept.ID
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	admin := &entity.User{
		Base: entity.Base{
			ID:         id.Next(),
			CreateBy:   0,
			CreateTime: now,
			UpdateTime: &now,
			Remark:     "系统初始化创建",
		},
		Username:      "admin",
		Nickname:      "超级管理员",
		Password:      hash,
		DeptID:        deptID,
		Sex:           0,
		Status:        1,
		PwdUpdateTime: &now,
		IsSuper:       true,
		TenantID:      tenantID,
	}
	if err := repo.DB.WithContext(ctx).Create(admin).Error; err != nil {
		return err
	}

	// 绑定内置超管角色
	var role entity.Role
	if err := repo.DB.WithContext(ctx).Where("code = ?", "super_admin").First(&role).Error; err == nil {
		_ = repo.DB.WithContext(ctx).Create(&entity.UserRole{UserID: admin.ID, RoleID: role.ID}).Error
	}

	if generated {
		logger.S().Warnw("已创建超级管理员账号，请立即登录并修改密码",
			"username", "admin", "password", password)
	} else {
		logger.S().Infow("已创建超级管理员账号", "username", "admin", "password", "(取自配置/环境变量)")
	}
	return nil
}
