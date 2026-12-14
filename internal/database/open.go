package database

import (
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	glog "gorm.io/gorm/logger"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/config"
)

// Open 按配置选择数据库驱动。
func Open(cfg config.MySQL) (*gorm.DB, error) {
	switch cfg.Driver {
	case "", "mysql":
		return OpenMySQL(cfg)
	case "sqlite":
		return OpenSQLite(cfg)
	default:
		return nil, fmt.Errorf("不支持的数据库驱动: %s", cfg.Driver)
	}
}

// OpenSQLite 打开纯 Go SQLite（无需 CGO），用于开发/演示/单机部署。
func OpenSQLite(cfg config.MySQL) (*gorm.DB, error) {
	path := cfg.SQLitePath
	if path == "" {
		path = "./data/sdwan.db"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("创建 SQLite 目录失败: %w", err)
	}
	dsn := path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		NamingStrategy: schema.NamingStrategy{SingularTable: true},
		NowFunc:        func() time.Time { return time.Now().Local() },
		Logger: glog.New(discardWriter{}, glog.Config{
			SlowThreshold:             time.Duration(cfg.SlowThresholdMS) * time.Millisecond,
			LogLevel:                  glog.Warn,
			IgnoreRecordNotFoundError: true,
		}),
	})
	if err != nil {
		return nil, fmt.Errorf("打开 SQLite 失败: %w", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxOpenConns(1) // SQLite 单写者，避免 SQLITE_BUSY
	sqlDB.SetMaxIdleConns(1)
	if err := sqlDB.Ping(); err != nil {
		return nil, fmt.Errorf("SQLite 探活失败: %w", err)
	}
	return db, nil
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
func (discardWriter) Printf(string, ...any)       {}
