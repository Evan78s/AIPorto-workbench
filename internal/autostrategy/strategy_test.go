package autostrategy

import (
	"reflect"
	"testing"
)

func TestCatalogShape(t *testing.T) {
	all := All()
	if len(all) != 2 {
		t.Fatalf("want exactly 2 strategies, got %d", len(all))
	}
	if all[0].Code != string(QualitySpeed) || all[1].Code != string(QualityCost) {
		t.Fatalf("catalog order must be A(效果+速度) then B(效果+费用), got %+v", all)
	}
	for _, info := range all {
		if info.Name != "智能调度模型" || info.Description == "" || info.UserNote == "" || info.ProbeNote == "" {
			t.Errorf("incomplete strategy info: %+v", info)
		}
		if info.QualityWeight != QualityWeight || info.SecondWeight != SecondWeight {
			t.Errorf("weights not shared with the scoring constants: %+v", info)
		}
		if len(info.Dimensions) != 2 {
			t.Errorf("each strategy must carry two dimensions: %+v", info)
		}
	}
	if !reflect.DeepEqual(All()[0].Dimensions, []string{"效果", "速度"}) {
		t.Error("A must be 效果 + 速度")
	}
	if !reflect.DeepEqual(All()[1].Dimensions, []string{"效果", "费用"}) {
		t.Error("B must be 效果 + 费用")
	}
	// 副本：调用方改动不能污染全局清单。
	all[0].Label = "tampered"
	if All()[0].Label == "tampered" {
		t.Fatal("All() must return a copy")
	}
}

func TestNormalizeAndLookup(t *testing.T) {
	if !IsValid("quality_speed") || !IsValid("quality_cost") || IsValid("bogus") {
		t.Fatal("IsValid must whitelist exactly the two strategies")
	}
	if Normalize(" quality_speed ") != QualitySpeed {
		t.Fatal("trim must be applied")
	}
	if Normalize("") != Default || Normalize("bogus") != Default {
		t.Fatal("unknown strategy must fall back to the default, never disable auto")
	}
	if Lookup("bogus").Code != string(Default) {
		t.Fatal("Lookup must return the default row for unknown codes")
	}
	if Default != QualityCost {
		t.Fatal("default must stay compatible with the old cheapest-first behaviour")
	}
}

func TestRelativeAndDimensions(t *testing.T) {
	if got := Relative(1.8, 1.8, 60); got != 100 {
		t.Fatalf("cheapest must score 100, got %v", got)
	}
	if got := Relative(60, 1.8, 60); got != 0 {
		t.Fatalf("most expensive must score 0, got %v", got)
	}
	if got := Relative(30, 30, 30); got != 100 {
		t.Fatalf("single-value pool must not punish every candidate, got %v", got)
	}
	if got := Quality(88, 5); got != 88 {
		t.Fatalf("probe quality must pass through, got %v", got)
	}
	if got := Quality(88, 0); got != NeutralScore {
		t.Fatalf("no samples must give neutral quality, got %v", got)
	}
	if got := Speed(120, 0, 100, 500); got != NeutralScore {
		t.Fatalf("no samples must give neutral speed, got %v", got)
	}
	if got := Speed(120, 4, 100, 500); got != Relative(120, 100, 500) {
		t.Fatalf("speed must use the pool-relative normalization, got %v", got)
	}
}

func TestScorePrefersItsSecondDimension(t *testing.T) {
	// 同一效果分下，A 更看重速度，B 更看重省钱。
	aFast := Score(QualitySpeed, 80, 90, 10)
	aCheap := Score(QualitySpeed, 80, 20, 95)
	if aFast <= aCheap {
		t.Fatalf("A must prefer the faster model: fast=%v cheap=%v", aFast, aCheap)
	}
	bExpensive := Score(QualityCost, 80, 90, 10) // thrift 低
	bCheap := Score(QualityCost, 80, 20, 95)     // thrift 高
	if bExpensive >= bCheap {
		t.Fatalf("B must prefer the cheaper model: cheap=%v expensive=%v", bCheap, bExpensive)
	}
	// 不健康通道（效果低于下限）即使快或便宜，也要由 Usable 闸压到健康通道后面。
	if Usable(49.9) || !Usable(MinUsableQuality) || !Usable(NeutralScore) {
		t.Fatal("usable gate must reject unhealthy quality but keep unprobed models eligible")
	}
	// 无样本池（全中性分）里 A 完全不看费用、由费用做平手裁决，B 直接把省钱计入总分；
	// 两者最终顺序都按点数倍率升序，行为一致（顺序由 RankAutoPool 的测试锁死）。
	if Score(QualitySpeed, NeutralScore, NeutralScore, 10) != Score(QualitySpeed, NeutralScore, NeutralScore, 90) {
		t.Fatal("A must ignore cost when all dimensions are neutral")
	}
	if Score(QualityCost, NeutralScore, NeutralScore, 10) == Score(QualityCost, NeutralScore, NeutralScore, 90) {
		t.Fatal("B must account for cost")
	}
}
