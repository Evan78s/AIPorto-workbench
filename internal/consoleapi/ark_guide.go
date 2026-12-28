package consoleapi

import (
	"net/http"

	"aiporto/internal/capability"
)

// arkPricingGuide 给后台「套餐与价格」页下发方舟按量 / Agent Plan M / L 通道对比
// 与配置步骤。数据由 capability 包按官方价格表算出，唯一真源在
// internal/capability/ark_pricing.go；k 与后台建议倍率同源，不另写一份系数。
func (a *API) arkPricingGuide(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, capability.BuildArkChannelGuide(pricingCustomerCoefficient(a.cfg)))
}
