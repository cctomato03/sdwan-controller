package migrate

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"

	"github.com/cctomato03/sdwan-controller/internal/model/entity"
)

// sdwanEntityNames 用 AST 扫描 entity 包，列出所有 SDWAN 实体的类型名。
//
// 不用反射/人工清单：只要新增了 entity.SDWAN* 结构体，本测试就会要求它
// 出现在 SDWANModels() 里，否则 SQLite 模式下建表缺失、调用方运行期才炸
// （sdwan_node_token 漏迁移导致 Agent claim 500 即属此类）。
func sdwanEntityNames(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../model/entity/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("扫描 entity 目录失败: %v", err)
	}
	fset := token.NewFileSet()
	var names []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", f, err)
		}
		for _, decl := range af.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts := spec.(*ast.TypeSpec)
				if strings.HasPrefix(ts.Name.Name, "SDWAN") {
					if _, ok := ts.Type.(*ast.StructType); ok {
						names = append(names, ts.Name.Name)
					}
				}
			}
		}
	}
	return names
}

// TestSDWANModelsCoverAllEntities 保证 SDWANModels() 覆盖 entity 包中的每个 SDWAN 实体。
func TestSDWANModelsCoverAllEntities(t *testing.T) {
	registered := map[string]bool{}
	for _, m := range SDWANModels() {
		tn := reflect.TypeOf(m).Elem().Name()
		registered[tn] = true
	}
	var missing []string
	for _, n := range sdwanEntityNames(t) {
		if !registered[n] {
			missing = append(missing, n)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("以下 SDWAN 实体未加入 migrate.SDWANModels()，SQLite 模式将缺少对应表: %v", missing)
	}
}

// TestSDWANModelsTablesMatch 在内存库上执行 RunSQLite，逐一确认每个实体表真实存在，
// 并顺带校验表名与实体 TableName() 一致（防止同名漂移导致运行期 no such table）。
func TestSDWANModelsTablesMatch(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file::memory:?cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("打开内存 SQLite 失败: %v", err)
	}
	if err := RunSQLite(db); err != nil {
		t.Fatalf("RunSQLite 失败: %v", err)
	}
	for _, m := range SDWANModels() {
		stmt := &gorm.Statement{DB: db}
		if err := stmt.Parse(m); err != nil {
			t.Fatalf("解析模型失败 %T: %v", m, err)
		}
		tabler, ok := m.(schema.Tabler)
		if !ok {
			t.Fatalf("模型 %T 未实现 Tabler", m)
		}
		want := tabler.TableName()
		if got := stmt.Schema.Table; got != want {
			t.Fatalf("模型 %T 表名不一致: schema=%s TableName()=%s", m, got, want)
		}
		if !db.Migrator().HasTable(want) {
			t.Fatalf("表 %s 不存在（模型 %T）", want, m)
		}
	}
	// 焦点回归：claim 链路写入的令牌表必须存在。
	if !db.Migrator().HasTable(&entity.SDWANNodeToken{}) {
		t.Fatalf("sdwan_node_token 表缺失，Agent claim 将返回 500")
	}
}
