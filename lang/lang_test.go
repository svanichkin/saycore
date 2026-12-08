package lang_test

import (
	"testing"

	"github.com/svanichkin/saycore/lang"
	"github.com/svanichkin/saycore/lang/langtest"
)

func TestTextsComplete(t *testing.T) { langtest.Complete(t, "lang.go", lang.Own()) }

func TestMatch(t *testing.T) {
	for tag, want := range map[string]string{
		"ru":          "ru",
		"ru-RU":       "ru",
		"ru_RU.UTF-8": "ru",
		"pt-BR":       "pt",
		"zh-Hans-CN":  "zh",
		"zh-TW":       "zh-Hant",
		"zh-Hant-HK":  "zh-Hant",
		"no":          "nb",
		"nn-NO":       "nb",
		"EN-us":       "en",
	} {
		if got, ok := lang.Match(tag); !ok || got != want {
			t.Errorf("Match(%q) = %q, %v; want %q", tag, got, ok, want)
		}
	}
	for _, tag := range []string{"", "C", "xx-YY", "ar"} {
		if got, ok := lang.Match(tag); ok {
			t.Errorf("Match(%q) = %q, want none", tag, got)
		}
	}
}

func TestSet(t *testing.T) {
	defer lang.Set("en")
	if !lang.Set("ja-JP") || lang.Code() != "ja" || lang.T(lang.HomeGhost) == "" {
		t.Fatalf("ja: %s %q", lang.Code(), lang.T(lang.HomeGhost))
	}
	if lang.Set("xx") || lang.Code() != "ja" {
		t.Fatal("a language not spoken was set")
	}
	lang.Set("en")
	if got := lang.T(lang.HomeGhost); got != lang.Own().In("en")[lang.HomeGhost] {
		t.Fatalf("English: %q", got)
	}
}
