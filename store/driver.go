// store 包提供数据库驱动抽象
package store

import (
	"database/sql"
	"fmt"
	"os"
	"strings"

	_ "github.com/lib/pq"  // PostgreSQL 驱动
	_ "modernc.org/sqlite" // SQLite 驱动
)

// DBType 表示数据库类型
type DBType string

const (
	DBTypeSQLite   DBType = "sqlite"
	DBTypePostgres DBType = "postgres"
)

// DBConfig 数据库配置
type DBConfig struct {
	Type     DBType // sqlite 或 postgres
	Path     string // SQLite 文件路径（用于 sqlite）
	Host     string // PostgreSQL 主机（用于 postgres）
	Port     int    // PostgreSQL 端口（用于 postgres）
	User     string // PostgreSQL 用户（用于 postgres）
	Password string // PostgreSQL 密码（用于 postgres）
	DBName   string // PostgreSQL 数据库名（用于 postgres）
	SSLMode  string // PostgreSQL SSL 模式（用于 postgres）
}

// DBDriver 数据库驱动抽象
type DBDriver struct {
	Type DBType
	db   *sql.DB
}

// NewDBDriver 根据配置创建数据库驱动
func NewDBDriver(cfg DBConfig) (*DBDriver, error) {
	var db *sql.DB
	var err error

	switch cfg.Type {
	case DBTypeSQLite:
		db, err = openSQLite(cfg.Path)
	case DBTypePostgres:
		db, err = openPostgres(cfg)
	default:
		return nil, fmt.Errorf("unsupported database type: %s", cfg.Type)
	}

	if err != nil {
		return nil, err
	}

	return &DBDriver{Type: cfg.Type, db: db}, nil
}

// NewDBDriverFromEnv 根据环境变量创建数据库驱动
// DB_TYPE：sqlite（默认）或 postgres
// SQLite：DB_PATH（默认：data/data.db）
// 用于 PostgreSQL：DB_HOST、DB_PORT、DB_USER、DB_PASSWORD、DB_NAME、DB_SSLMODE
func NewDBDriverFromEnv() (*DBDriver, error) {
	dbType := DBType(strings.ToLower(getEnv("DB_TYPE", "sqlite")))

	switch dbType {
	case DBTypeSQLite:
		path := getEnv("DB_PATH", "data/data.db")
		return NewDBDriver(DBConfig{Type: DBTypeSQLite, Path: path})

	case DBTypePostgres:
		port := 5432
		if p := os.Getenv("DB_PORT"); p != "" {
			fmt.Sscanf(p, "%d", &port)
		}
		return NewDBDriver(DBConfig{
			Type:     DBTypePostgres,
			Host:     getEnv("DB_HOST", "localhost"),
			Port:     port,
			User:     getEnv("DB_USER", "postgres"),
			Password: os.Getenv("DB_PASSWORD"),
			DBName:   getEnv("DB_NAME", "nofx"),
			SSLMode:  getEnv("DB_SSLMODE", "disable"),
		})

	default:
		return nil, fmt.Errorf("unsupported DB_TYPE: %s (use 'sqlite' or 'postgres')", dbType)
	}
}

// DB 返回底层数据库连接
func (d *DBDriver) DB() *sql.DB {
	return d.db
}

// Close 关闭数据库连接
func (d *DBDriver) Close() error {
	return d.db.Close()
}

// AutoIncrement 返回当前数据库的自增语法
func (d *DBDriver) AutoIncrement() string {
	switch d.Type {
	case DBTypePostgres:
		return "SERIAL"
	default:
		return "INTEGER PRIMARY KEY AUTOINCREMENT"
	}
}

// Placeholder 返回参数化查询的占位符
// SQLite 使用 ?，PostgreSQL 使用 $1、$2 等。
func (d *DBDriver) Placeholder(index int) string {
	switch d.Type {
	case DBTypePostgres:
		return fmt.Sprintf("$%d", index)
	default:
		return "?"
	}
}

// ConvertPlaceholders 将 ? 占位符转换为数据库专用格式
func (d *DBDriver) ConvertPlaceholders(query string) string {
	if d.Type != DBTypePostgres {
		return query
	}

	// 为 PostgreSQL 将 ? 转换为 $1、$2 等
	result := query
	index := 1
	for strings.Contains(result, "?") {
		result = strings.Replace(result, "?", fmt.Sprintf("$%d", index), 1)
		index++
	}
	return result
}

// TableExists 检查表是否存在
func (d *DBDriver) TableExists(tableName string) (bool, error) {
	var exists bool
	var query string

	switch d.Type {
	case DBTypePostgres:
		query = `SELECT EXISTS (
			SELECT FROM information_schema.tables
			WHERE table_schema = 'public' AND table_name = $1
		)`
	default:
		query = `SELECT EXISTS (
			SELECT 1 FROM sqlite_master
			WHERE type = 'table' AND name = ?
		)`
	}

	query = d.ConvertPlaceholders(query)
	err := d.db.QueryRow(query, tableName).Scan(&exists)
	return exists, err
}

// UpsertSyntax 返回当前数据库的 upsert 语法
// SQLite 语法：INSERT ... ON CONFLICT(...) DO UPDATE SET ...
// PostgreSQL 语法：INSERT ... ON CONFLICT(...) DO UPDATE SET ...
// 现代版本中二者语法相同
func (d *DBDriver) UpsertSyntax() string {
	return "ON CONFLICT"
}

// openSQLite 打开 SQLite 数据库
func openSQLite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("failed to open SQLite database: %w", err)
	}

	// SQLite 配置
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	// 启用外键约束
	if _, err := db.Exec(`PRAGMA foreign_keys = ON`); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to enable foreign keys: %w", err)
	}

	// 使用 DELETE 模式以兼容 Docker
	if _, err := db.Exec("PRAGMA journal_mode=DELETE"); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to set journal_mode: %w", err)
	}

	// 设置 synchronous=FULL
	if _, err := db.Exec("PRAGMA synchronous=FULL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to set synchronous: %w", err)
	}

	// 设置 busy_timeout
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to set busy_timeout: %w", err)
	}

	return db, nil
}

// openPostgres 打开 PostgreSQL 数据库
func openPostgres(cfg DBConfig) (*sql.DB, error) {
	connStr := fmt.Sprintf(
		"host=%s port=%d user=%s password=%s dbname=%s sslmode=%s",
		cfg.Host, cfg.Port, cfg.User, cfg.Password, cfg.DBName, cfg.SSLMode,
	)

	db, err := sql.Open("postgres", connStr)
	if err != nil {
		return nil, fmt.Errorf("failed to open PostgreSQL database: %w", err)
	}

	// PostgreSQL 配置
	db.SetMaxOpenConns(25)
	db.SetMaxIdleConns(5)

	// 测试连接
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("failed to connect to PostgreSQL: %w", err)
	}

	return db, nil
}

// getEnv 获取环境变量，支持默认值
func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// convertQuery 为 PostgreSQL 将 ? 占位符转换为 $1、$2
// 并处理其他数据库特有的语法差异
func convertQuery(query string, dbType DBType) string {
	if dbType != DBTypePostgres {
		return query
	}
	result := query

	// 为 PostgreSQL 将 ? 转换为 $1、$2 等
	index := 1
	for strings.Contains(result, "?") {
		result = strings.Replace(result, "?", fmt.Sprintf("$%d", index), 1)
		index++
	}

	// 将 datetime('now') 转换为 CURRENT_TIMESTAMP
	result = strings.ReplaceAll(result, "datetime('now')", "CURRENT_TIMESTAMP")

	// 移除 ORDER BY 中的 datetime() 包装（PostgreSQL 时间戳可直接正确排序）
	// 用于处理 "ORDER BY datetime(column) DESC" 这类写法
	result = strings.ReplaceAll(result, "datetime(updated_at)", "updated_at")
	result = strings.ReplaceAll(result, "datetime(created_at)", "created_at")

	return result
}

// boolDefault 返回适用于 COALESCE 的数据库对应布尔默认值
// 用于 COALESCE(column, %s) 这类查询
func boolDefault(dbType DBType, value bool) string {
	if dbType == DBTypePostgres {
		if value {
			return "TRUE"
		}
		return "FALSE"
	}
	if value {
		return "1"
	}
	return "0"
}
