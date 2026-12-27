package store

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestNewDBDriverSQLiteMethods(t *testing.T) {
	path := filepath.Join(t.TempDir(), "driver.db")
	d, err := NewDBDriver(DBConfig{Type: DBTypeSQLite, Path: path})
	if err != nil {
		t.Fatalf("NewDBDriver: %v", err)
	}
	defer d.Close()

	if d.Type != DBTypeSQLite {
		t.Fatalf("Type = %q", d.Type)
	}
	if d.DB() == nil {
		t.Fatal("DB() 不应为 nil")
	}
	if d.AutoIncrement() != "INTEGER PRIMARY KEY AUTOINCREMENT" {
		t.Fatalf("AutoIncrement = %q", d.AutoIncrement())
	}
	if d.Placeholder(1) != "?" || d.Placeholder(3) != "?" {
		t.Fatal("SQLite 占位符应为 ?")
	}
	if q := "SELECT * FROM t WHERE a = ? AND b = ?"; d.ConvertPlaceholders(q) != q {
		t.Fatalf("SQLite 不应改写占位符：%s", d.ConvertPlaceholders(q))
	}
	if d.UpsertSyntax() != "ON CONFLICT" {
		t.Fatalf("UpsertSyntax = %q", d.UpsertSyntax())
	}

	exists, err := d.TableExists("demo")
	if err != nil {
		t.Fatalf("TableExists: %v", err)
	}
	if exists {
		t.Fatal("尚不存在的表应返回 false")
	}
	if _, err := d.DB().Exec("CREATE TABLE demo (id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	exists, err = d.TableExists("demo")
	if err != nil || !exists {
		t.Fatalf("已创建的表应返回 true：exists=%v err=%v", exists, err)
	}
	if err := d.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestNewDBDriverRejectsUnsupportedType(t *testing.T) {
	_, err := NewDBDriver(DBConfig{Type: DBType("mysql")})
	if err == nil || !strings.Contains(err.Error(), "unsupported database type") {
		t.Fatalf("不支持的类型应报错，实际：%v", err)
	}
}

func TestNewDBDriverFromEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "env.db")
	t.Setenv("DB_TYPE", "SQLite")
	t.Setenv("DB_PATH", path)

	d, err := NewDBDriverFromEnv()
	if err != nil {
		t.Fatalf("NewDBDriverFromEnv: %v", err)
	}
	if d.Type != DBTypeSQLite {
		t.Fatalf("DB_TYPE 应规范化小写，实际 %q", d.Type)
	}
	_ = d.Close()

	t.Setenv("DB_TYPE", "oracle")
	if _, err := NewDBDriverFromEnv(); err == nil || !strings.Contains(err.Error(), "unsupported DB_TYPE") {
		t.Fatalf("非法 DB_TYPE 应报错，实际：%v", err)
	}
}

func TestPostgresDialectHelpers(t *testing.T) {
	d := &DBDriver{Type: DBTypePostgres}
	if d.AutoIncrement() != "SERIAL" {
		t.Fatalf("AutoIncrement = %q", d.AutoIncrement())
	}
	if d.Placeholder(2) != "$2" {
		t.Fatalf("Placeholder(2) = %q", d.Placeholder(2))
	}
	got := d.ConvertPlaceholders("SELECT * FROM t WHERE a = ? AND b = ?")
	if got != "SELECT * FROM t WHERE a = $1 AND b = $2" {
		t.Fatalf("ConvertPlaceholders = %q", got)
	}
	if d.UpsertSyntax() != "ON CONFLICT" {
		t.Fatalf("UpsertSyntax = %q", d.UpsertSyntax())
	}
}

func TestConvertQueryForPostgres(t *testing.T) {
	q := "SELECT * FROM t WHERE a = ? AND b = ? ORDER BY datetime(updated_at) DESC"
	got := convertQuery(q, DBTypePostgres)
	want := "SELECT * FROM t WHERE a = $1 AND b = $2 ORDER BY updated_at DESC"
	if got != want {
		t.Fatalf("convertQuery = %q，期望 %q", got, want)
	}
	if got := convertQuery("SELECT datetime('now')", DBTypePostgres); got != "SELECT CURRENT_TIMESTAMP" {
		t.Fatalf("datetime('now') 未转换：%q", got)
	}
	// 非 PostgreSQL 原样返回
	if got := convertQuery(q, DBTypeSQLite); got != q {
		t.Fatalf("SQLite 不应改写查询：%q", got)
	}
}

func TestBoolDefaultAndGetEnv(t *testing.T) {
	if boolDefault(DBTypePostgres, true) != "TRUE" || boolDefault(DBTypePostgres, false) != "FALSE" {
		t.Fatal("PostgreSQL 布尔默认值错误")
	}
	if boolDefault(DBTypeSQLite, true) != "1" || boolDefault(DBTypeSQLite, false) != "0" {
		t.Fatal("SQLite 布尔默认值错误")
	}

	t.Setenv("NOFX_TEST_DRIVER_KEY", "")
	if got := getEnv("NOFX_TEST_DRIVER_KEY", "fallback"); got != "fallback" {
		t.Fatalf("未设置时应返回默认值，实际 %q", got)
	}
	t.Setenv("NOFX_TEST_DRIVER_KEY", "set-value")
	if got := getEnv("NOFX_TEST_DRIVER_KEY", "fallback"); got != "set-value" {
		t.Fatalf("已设置时应返回环境变量值，实际 %q", got)
	}
}
