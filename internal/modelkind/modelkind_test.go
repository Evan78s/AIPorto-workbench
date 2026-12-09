package modelkind

import "testing"

func TestCatalogOrderAndDefaults(t *testing.T) {
	all := All()
	if len(all) == 0 {
		t.Fatal("catalog must not be empty")
	}
	if all[0].Code != string(Text) {
		t.Errorf("text must be the first kind (also the DB default), got %q", all[0].Code)
	}
	seen := map[string]bool{}
	for _, k := range all {
		if k.Code == "" || k.Label == "" || k.Note == "" {
			t.Errorf("kind %+v has empty code/label/note", k)
		}
		if seen[k.Code] {
			t.Errorf("duplicate kind code %q", k.Code)
		}
		seen[k.Code] = true
	}
	// All() 返回副本，调用方改动不能污染全局顺序与文案。
	all[0].Label = "tampered"
	if All()[0].Label == "tampered" {
		t.Fatal("All() must return a copy, not the shared catalog")
	}
}

func TestNormalizeAndLookup(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", string(Text)},
		{"   ", string(Text)},
		{"text", "text"},
		{" video ", "video"},
		{"unknown-kind", string(Text)},
		{"TEXT", string(Text)}, // 大小写敏感：写入侧必须校验，不接受变体
	}
	for _, c := range cases {
		if got := Normalize(c.in); got != c.want {
			t.Errorf("Normalize(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if IsValid("image") != true || IsValid("IMAGE") != false {
		t.Error("IsValid must match catalog codes exactly")
	}
	info := Lookup("nope")
	if info.Code != string(Text) || info.Label == "" {
		t.Errorf("unknown kind must fall back to a fully populated text info, got %+v", info)
	}
}
