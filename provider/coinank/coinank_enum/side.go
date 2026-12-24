package coinank_enum

type Side string

const (
	To   Side = "to"   // 从时间 ts 向前搜索
	From Side = "from" // 从时间 ts 向后搜索
)
