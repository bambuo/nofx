package types

import (
	"fmt"
	"strconv"
)

// ParseFloatField 解析交易所 API 响应中的数字字符串字段。
// 空字符串按零处理，因为交易所通常会在字段无值时省略它
// （例如无持仓时的未实现 PnL）。非空
// 值解析失败时返回包含字段名的错误，使格式错误的
// API 响应暴露出来，而不是静默变成零余额。
func ParseFloatField(field, value string) (float64, error) {
	if value == "" {
		return 0, nil
	}
	v, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return 0, fmt.Errorf("failed to parse %s value %q: %w", field, value, err)
	}
	return v, nil
}
