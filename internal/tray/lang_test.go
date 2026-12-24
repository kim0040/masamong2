package tray

import "testing"

func TestLanguageOf(t *testing.T) {
	for _, tc := range []struct {
		name  string
		names []string
		want  string
	}{
		{"korean", []string{"ko_KR.UTF-8"}, "ko"},
		{"korean short", []string{"ko"}, "ko"},
		{"japanese", []string{"ja_JP.UTF-8"}, "ja"},
		{"spanish", []string{"es_ES.UTF-8"}, "es"},
		{"simplified china", []string{"zh_CN.UTF-8"}, "zh-Hans"},
		{"simplified singapore", []string{"zh_SG.UTF-8"}, "zh-Hans"},
		{"simplified script", []string{"zh-Hans-CN"}, "zh-Hans"},
		{"plain chinese", []string{"zh"}, "zh-Hans"},
		{"traditional taiwan is english", []string{"zh_TW.UTF-8"}, "en"},
		{"traditional hong kong is english", []string{"zh_HK"}, "en"},
		{"traditional macau is english", []string{"zh_MO"}, "en"},
		{"traditional script is english", []string{"zh-Hant-TW"}, "en"},
		{"english", []string{"en_US.UTF-8"}, "en"},
		{"unsupported language", []string{"fr_FR.UTF-8"}, "en"},
		{"C says nothing", []string{"C"}, ""},
		{"POSIX says nothing", []string{"POSIX"}, ""},
		{"C.UTF-8 says nothing", []string{"C.UTF-8"}, ""},
		{"C falls through", []string{"C", "ko_KR.UTF-8"}, "ko"},
		{"POSIX falls through to japanese", []string{"POSIX", "ja_JP.UTF-8"}, "ja"},
		{"C.UTF-8 falls through", []string{"C.UTF-8", "", "zh_CN.UTF-8"}, "zh-Hans"},
		{"empty falls through", []string{"", "es_ES.UTF-8"}, "es"},
		{"first real locale decides", []string{"fr_FR.UTF-8", "ko_KR.UTF-8"}, "en"},
		{"modifier is ignored", []string{"ko_KR.UTF-8@euro"}, "ko"},
		{"none", nil, ""},
	} {
		if got := languageOf(tc.names); got != tc.want {
			t.Errorf("%s %v: %q, want %q", tc.name, tc.names, got, tc.want)
		}
	}
}
