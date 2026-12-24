package mcp

// Logger 接口（抽象依赖）
// 使用 Printf 风格的方法名，便于与 logrus、zap 等主流日志库集成。
// 默认使用全局 logger 包（参见 mcp/config.go）
type Logger interface {
	Debugf(format string, args ...any)
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
	Errorf(format string, args ...any)
}

// noopLogger 空操作日志实现（用于测试）
type noopLogger struct{}

func (l *noopLogger) Debugf(format string, args ...any) {}
func (l *noopLogger) Infof(format string, args ...any)  {}
func (l *noopLogger) Warnf(format string, args ...any)  {}
func (l *noopLogger) Errorf(format string, args ...any) {}

// NewNoopLogger 创建空操作日志器（用于测试）
func NewNoopLogger() Logger {
	return &noopLogger{}
}
