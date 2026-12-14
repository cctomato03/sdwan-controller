// Package migrations 内嵌 SQL 迁移脚本，编译进二进制，部署时无需额外文件。
package migrations

import "embed"

// FS 包含全部 .sql 迁移脚本。
//
//go:embed *.sql
var FS embed.FS

// SQLiteSeed 是 SQLite 模式使用的种子脚本（由 migrations/*.sql 中的种子语句转换而来）。
// SQLite 模式不执行 MySQL 迁移脚本，菜单/权限/参数等种子数据统一由该文件写入。
//
//go:embed seed_sqlite.sql
var SQLiteSeed string
