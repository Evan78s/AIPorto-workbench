package modality

import (
	"reflect"
	"testing"
)

func TestNormalizeSet(t *testing.T) {
	cases := []struct {
		name string
		raw  []string
		want []string
	}{
		{"empty falls back to text", nil, []string{"text"}},
		{"all invalid falls back to text", []string{"bogus", ""}, []string{"text"}},
		{"dedupe and catalog order", []string{"video", "text", "image", "video"}, []string{"text", "image", "video"}},
		{"full multimodal", []string{"text", "image", "audio", "video"}, []string{"text", "image", "audio", "video"}},
		{"whitespace trimmed", []string{" text ", "image"}, []string{"text", "image"}},
		{"case sensitive", []string{"TEXT"}, []string{"text"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NormalizeSet(tc.raw); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("NormalizeSet(%v) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestCovers(t *testing.T) {
	cases := []struct {
		cap, req []string
		want     bool
	}{
		{[]string{"text", "image"}, []string{"text"}, true},
		{[]string{"text", "image"}, []string{"text", "image"}, true},
		{[]string{"text", "image", "audio", "video"}, []string{"text", "video"}, true},
		{[]string{"text"}, []string{"text", "image"}, false},
		{[]string{"text", "image"}, []string{"text", "audio"}, false},
		{[]string{"text"}, nil, true},
	}
	for _, tc := range cases {
		if got := Covers(tc.cap, tc.req); got != tc.want {
			t.Errorf("Covers(%v, %v) = %v, want %v", tc.cap, tc.req, got, tc.want)
		}
	}
}

func TestCatalogStable(t *testing.T) {
	all := All()
	if len(all) != 4 || all[0].Code != "text" {
		t.Fatalf("text must be first, got %v", all)
	}
	all[0].Label = "tampered"
	if All()[0].Label == "tampered" {
		t.Fatal("All() must return a copy")
	}
	for _, info := range All() {
		if !IsValid(info.Code) || Lookup(info.Code).Label != info.Label {
			t.Errorf("inconsistent catalog entry: %v", info)
		}
	}
}
