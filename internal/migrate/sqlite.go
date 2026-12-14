package migrate

import (
	"github.com/cctomato03/sdwan-controller/internal/model/entity"

	"gorm.io/gorm"
)

// RunSQLite 在 SQLite 模式下用 GORM AutoMigrate 建表。
// SQL 迁移脚本包含 MySQL 专有语法（COMMENT/ENGINE/unsigned 等），SQLite 模式改走模型定义，
// 两条路径保持字段一致；生产仍推荐 MySQL + 版本化 SQL 迁移。
func RunSQLite(db *gorm.DB) error {
	models := []any{
		&entity.Tenant{}, &entity.Dept{}, &entity.Post{}, &entity.User{},
		&entity.Role{}, &entity.Menu{}, &entity.RoleMenu{}, &entity.RoleDept{},
		&entity.UserRole{}, &entity.UserPost{}, &entity.DictType{}, &entity.DictData{},
		&entity.Config{}, &entity.File{}, &entity.LoginLog{}, &entity.OperLog{},
		&entity.Notice{}, &entity.NoticeRead{}, &entity.Message{}, &entity.Todo{},
		&entity.SiteConfig{}, &entity.Job{}, &entity.JobLog{},
	}
	models = append(models, SDWANModels()...)
	return db.AutoMigrate(models...)
}
