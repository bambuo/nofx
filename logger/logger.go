package logger

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
)

var (
	// Log 是全局日志实例
	Log *logrus.Logger
	// logFile 保存当前日志文件句柄
	logFile *os.File
)

// compactFormatter 是用于输出更简洁日志的自定义格式化器
type compactFormatter struct {
	logrus.TextFormatter
}

func (f *compactFormatter) Format(entry *logrus.Entry) ([]byte, error) {
	level := strings.ToUpper(entry.Level.String())[0:4]
	timestamp := entry.Time.Format("01-02 15:04:05")

	// 跳过调用栈帧以找到实际调用方（跳过 logrus 和本项目的包装函数）
	caller := ""
	for i := 3; i < 10; i++ {
		_, file, line, ok := runtime.Caller(i)
		if !ok {
			break
		}
		// 跳过 logrus 内部及本项目的 logger.go
		if !strings.Contains(file, "logrus") && !strings.HasSuffix(file, "logger/logger.go") {
			// 从路径获取包名（例如 "nofx/manager/trader_manager.go" -> "manager"）
			dir := filepath.Dir(file)
			pkg := filepath.Base(dir)
			caller = fmt.Sprintf("%s/%s:%d", pkg, filepath.Base(file), line)
			break
		}
	}

	msg := fmt.Sprintf("%s [%s] %s %s\n", timestamp, level, caller, entry.Message)
	return []byte(msg), nil
}

func init() {
	// 自动初始化默认日志器，确保调用 Init 前也能正常工作
	Log = logrus.New()
	Log.SetLevel(logrus.InfoLevel)
	Log.SetFormatter(&compactFormatter{})
	Log.SetOutput(os.Stdout)
}

// ============================================================================
// 初始化函数
// ============================================================================

// Init 初始化全局日志器
// 如果 config 为 nil，则使用默认配置（输出到控制台，info 级别）
func Init(cfg *Config) error {
	Log = logrus.New()

	// 未提供配置时使用默认值
	if cfg == nil {
		cfg = &Config{Level: "info"}
	}

	// 设置默认值
	cfg.SetDefaults()

	// 设置日志级别
	level, err := logrus.ParseLevel(cfg.Level)
	if err != nil {
		level = logrus.InfoLevel
	}
	Log.SetLevel(level)

	// 设置紧凑格式化器
	Log.SetFormatter(&compactFormatter{})

	// 设置日志文件输出（同时写入 stdout 和文件）
	logDir := "data"
	if err := os.MkdirAll(logDir, 0755); err == nil {
		logFileName := filepath.Join(logDir, fmt.Sprintf("nofx_%s.log", time.Now().Format("2006-01-02")))
		f, err := os.OpenFile(logFileName, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err == nil {
			logFile = f
			// 同时写入 stdout 和文件
			Log.SetOutput(io.MultiWriter(os.Stdout, f))
		} else {
			Log.SetOutput(os.Stdout)
		}
	} else {
		Log.SetOutput(os.Stdout)
	}

	Log.SetReportCaller(true)

	return nil
}

// InitWithSimpleConfig 使用简化配置初始化日志器
// 适用于仅需基础功能的场景
func InitWithSimpleConfig(level string) error {
	return Init(&Config{Level: level})
}

// Shutdown 优雅关闭日志器
func Shutdown() {
	if logFile != nil {
		logFile.Close()
		logFile = nil
	}
}

// ============================================================================
// 日志记录函数
// ============================================================================

// WithFields 创建带字段的日志条目
func WithFields(fields logrus.Fields) *logrus.Entry {
	return Log.WithFields(fields)
}

// WithField 创建仅含单个字段的日志条目
func WithField(key string, value any) *logrus.Entry {
	return Log.WithField(key, value)
}

// 添加 debug、info、warn
func Debug(args ...any) {
	Log.Debug(args...)
}

func Info(args ...any) {
	Log.Info(args...)
}

func Warn(args ...any) {
	Log.Warn(args...)
}

func Debugf(format string, args ...any) {
	Log.Debugf(format, args...)
}

func Infof(format string, args ...any) {
	Log.Infof(format, args...)
}

func Warnf(format string, args ...any) {
	Log.Warnf(format, args...)
}

func Error(args ...any) {
	Log.Error(args...)
}

func Errorf(format string, args ...any) {
	Log.Errorf(format, args...)
}

func Fatal(args ...any) {
	Log.Fatal(args...)
}

func Fatalf(format string, args ...any) {
	Log.Fatalf(format, args...)
}

func Panic(args ...any) {
	Log.Panic(args...)
}

func Panicf(format string, args ...any) {
	Log.Panicf(format, args...)
}

// ============================================================================
// MCP 日志适配器
// ============================================================================

// MCPLogger 适配器，使 MCP 包可以使用全局日志器
// 实现 mcp.Logger 接口
type MCPLogger struct{}

// NewMCPLogger 创建 MCP 日志适配器
func NewMCPLogger() *MCPLogger {
	return &MCPLogger{}
}

func (l *MCPLogger) Debugf(format string, args ...any) {
	Log.Debugf(format, args...)
}

func (l *MCPLogger) Infof(format string, args ...any) {
	Log.Infof(format, args...)
}

func (l *MCPLogger) Warnf(format string, args ...any) {
	Log.Warnf(format, args...)
}

func (l *MCPLogger) Errorf(format string, args ...any) {
	Log.Errorf(format, args...)
}
