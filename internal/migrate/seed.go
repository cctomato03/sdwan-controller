package migrate

import (
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"

	"github.com/cctomato03/sdwan-controller/migrations"
)

// seedVersion 记录 SQLite 种子脚本的版本。升级种子脚本时递增，启动时会整体重放（全部语句幂等）。
const seedVersion = "7"

// RunSQLiteSeed 在 SQLite 模式下写入菜单/权限/参数等种子数据。
//
// SQLite 模式只做 AutoMigrate，不执行 migrations/*.up.sql（MySQL 专有语法），
// 因此菜单、角色权限、公开参数等需要由该函数补齐，否则登录后没有任何菜单与路由。
// 脚本全部是 INSERT OR IGNORE / 带 WHERE 的 UPDATE，按行执行，整体重放是幂等的。
func RunSQLiteSeed(db *gorm.DB) error {
	if err := db.Exec("CREATE TABLE IF NOT EXISTS seed_migrations (version TEXT PRIMARY KEY, applied_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP)").Error; err != nil {
		return fmt.Errorf("创建种子版本表失败: %w", err)
	}
	var count int64
	if err := db.Table("seed_migrations").Where("version = ?", seedVersion).Count(&count).Error; err != nil {
		return fmt.Errorf("读取种子版本失败: %w", err)
	}
	if count > 0 {
		return nil
	}
	// 分两遍执行：先 INSERT（补齐行），再归一 NULL，最后 UPDATE。
	// AutoMigrate 不生成列默认值：省略的列是 NULL，而种子脚本用 `col = ''`/`deleted = 0`
	// 做幂等判断与过滤，若不归一，UPDATE 永远命中不到这些行。
	type seedStmt struct {
		line int
		sql  string
	}
	var inserts, updates []seedStmt
	for i, line := range strings.Split(migrations.SQLiteSeed, "\n") {
		stmt := strings.TrimSpace(line)
		if stmt == "" || strings.HasPrefix(stmt, "--") {
			continue
		}
		stmt = strings.TrimSuffix(stmt, ";")
		if strings.HasPrefix(strings.ToUpper(stmt), "INSERT") {
			inserts = append(inserts, seedStmt{i + 1, stmt})
		} else {
			updates = append(updates, seedStmt{i + 1, stmt})
		}
	}
	for _, st := range inserts {
		if err := seedExec(db, st.sql); err != nil {
			return fmt.Errorf("执行种子脚本第 %d 行失败: %w", st.line, err)
		}
	}
	if err := normalizeSeedNulls(db); err != nil {
		return err
	}
	for _, st := range updates {
		if err := seedExec(db, st.sql); err != nil {
			return fmt.Errorf("执行种子脚本第 %d 行失败: %w", st.line, err)
		}
	}
	if err := remapSeedRoleMenus(db); err != nil {
		return err
	}
	return db.Exec("INSERT OR REPLACE INTO seed_migrations (version) VALUES (?)", seedVersion).Error
}

// normalizeSeedNulls 把 AutoMigrate 产生的 NULL 列归一为种子脚本期望的空值/0。
func normalizeSeedNulls(db *gorm.DB) error {
	for table := range seedSoftDeleteTables {
		if err := db.Exec("UPDATE " + table + " SET deleted = 0 WHERE deleted IS NULL").Error; err != nil {
			return fmt.Errorf("归一 %s.deleted 失败: %w", table, err)
		}
	}
	for _, stmt := range []string{
		"UPDATE sys_menu SET name_en = '' WHERE name_en IS NULL",
		"UPDATE sys_site_config SET login_sub_title = '' WHERE login_sub_title IS NULL",
	} {
		if err := db.Exec(stmt).Error; err != nil {
			return fmt.Errorf("归一空文本列失败: %w", err)
		}
	}
	return nil
}

// remapSeedRoleMenus 把种子里硬编码的内置角色 ID（1=超级管理员、2=普通用户）
// 重映射到 ensureBaseData 实际创建的角色。SQLite 下内置角色使用雪花 ID，
// 若不重映射，种子授予的菜单会挂在不存在的角色上。
func remapSeedRoleMenus(db *gorm.DB) error {
	pairs := []struct {
		seedID uint64
		code   string
	}{{1, "super_admin"}, {2, "common"}}
	for _, p := range pairs {
		var actual uint64
		if err := db.Raw("SELECT id FROM sys_role WHERE code = ? AND COALESCE(deleted, 0) = 0 ORDER BY id ASC LIMIT 1", p.code).Scan(&actual).Error; err != nil {
			return fmt.Errorf("查询内置角色 %s 失败: %w", p.code, err)
		}
		if actual == 0 || actual == p.seedID {
			continue
		}
		// 先删除已存在的同菜单授权，避免复合主键 (role_id, menu_id) 冲突
		if err := db.Exec(`DELETE FROM sys_role_menu WHERE role_id = ? AND menu_id IN
			(SELECT menu_id FROM sys_role_menu WHERE role_id = ?)`, actual, p.seedID).Error; err != nil {
			return err
		}
		if err := db.Exec("UPDATE sys_role_menu SET role_id = ? WHERE role_id = ?", actual, p.seedID).Error; err != nil {
			return err
		}
		if err := db.Exec("DELETE FROM sys_role_menu WHERE role_id = ?", p.seedID).Error; err != nil {
			return err
		}
	}
	return nil
}

// seedSoftDeleteColumns 是嵌入 Base 的软删除列。
// SQLite 的 AutoMigrate 不生成列默认值，迁移脚本里省略这些列的 INSERT 会写入 NULL，
// 而产品查询统一带 deleted = 0 过滤，NULL 行将永远不可见。写入时统一补齐为 0。
var seedSoftDeleteTables = map[string]string{
	"sys_tenant": "deleted", "sys_dept": "deleted", "sys_user": "deleted", "sys_role": "deleted",
	"sys_menu": "deleted", "sys_post": "deleted", "sys_dict_type": "deleted", "sys_dict_data": "deleted",
	"sys_config": "deleted", "sys_job": "deleted", "sys_notice": "deleted", "sys_site_config": "deleted",
	"sdwan_network": "deleted", "sdwan_security_domain": "deleted", "sdwan_ca": "deleted",
}

var seedInsertCols = regexp.MustCompile(`(?i)^INSERT OR IGNORE INTO\s+` + "`?" + `(\w+)` + "`?" + `\s*\(([^)]*)\)`)

// seedExec 执行单条种子语句；对省略 deleted 列的 INSERT 补一个 deleted 列与其默认值。
func seedExec(db *gorm.DB, stmt string) error {
	m := seedInsertCols.FindStringSubmatch(stmt)
	if m == nil || seedSoftDeleteTables[m[1]] == "" {
		return db.Exec(stmt).Error
	}
	table, colList := m[1], m[2]
	for _, c := range strings.Split(colList, ",") {
		if strings.EqualFold(strings.Trim(strings.TrimSpace(c), "`"), "deleted") {
			return db.Exec(stmt).Error
		}
	}
	// 在列清单末尾追加 deleted，并在每个 VALUES 元组末尾追加 0
	head := fmt.Sprintf("INSERT OR IGNORE INTO %s (%s, deleted) VALUES ", table, colList)
	values := strings.TrimSpace(stmt[strings.Index(stmt, " VALUES ")+len(" VALUES "):])
	var b strings.Builder
	b.WriteString(head)
	depth := 0
	for i := 0; i < len(values); i++ {
		ch := values[i]
		switch ch {
		case '(':
			depth++
			b.WriteByte(ch)
		case ')':
			depth--
			if depth == 0 {
				b.WriteString(", 0)")
			} else {
				b.WriteByte(ch)
			}
		default:
			b.WriteByte(ch)
		}
	}
	return db.Exec(b.String()).Error
}
