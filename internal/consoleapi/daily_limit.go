package consoleapi

// 日闸额度由套餐月点数额度自动派生的唯一真源。
//
// 运营口径：每个套餐的「每日点数额度」= 月点数额度 ÷ 20，不再手填。
// 这样 20 天用完月额度是设计上限，单日最多消耗月额度的 5%，
// 既能防止某一天把整个月耗光，又不会把轻量套餐卡得过死。
//
// 链路：plans.daily_token_limit 是鉴权硬闸的唯一真源（auth.go 实时 JOIN 读取），
// api_keys.daily_token_limit 与 subscriptions.quota_override 里的同名键只是快照 /
// 历史展示，不参与鉴权，但一律用同一个函数派生，避免后台显示与真实硬闸不一致。
const DailyCreditDivisor int64 = 20

// DailyCreditLimit 由套餐月点数额度算出每日点数额度（向下取整，至少 1 点）。
// monthly <= 0 时返回 0，表示「未配置」，调用方应拒绝写入而不是造出一个日闸。
func DailyCreditLimit(monthly int64) int64 {
	if monthly <= 0 {
		return 0
	}
	d := monthly / DailyCreditDivisor
	if d < 1 {
		return 1
	}
	return d
}
