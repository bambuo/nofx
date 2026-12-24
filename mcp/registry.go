package mcp

// providerRegistry 将 provider 名称映射到工厂函数。
var providerRegistry = map[string]func(...ClientOption) AIClient{}

// RegisterProvider 注册 provider 工厂函数。
// 由 provider/payment 子包在其 init() 函数中调用。
func RegisterProvider(name string, factory func(...ClientOption) AIClient) {
	providerRegistry[name] = factory
}

// NewAIClientByProvider 使用注册表按 provider 名称创建 AIClient。
// provider 未注册时返回 nil。
func NewAIClientByProvider(name string, opts ...ClientOption) AIClient {
	factory, ok := providerRegistry[name]
	if !ok {
		return nil
	}
	return factory(opts...)
}
