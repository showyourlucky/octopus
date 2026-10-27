package model

import "testing"

func TestSettingValidateModelFilter(t *testing.T) {
	cases := []struct {
		value   string
		wantErr bool
	}{
		{"", false},
		{"^(gpt|claude)", false},
		{"gpt-4[o]", false},
		{"[", true},    // 未闭合的字符组
		{"a)**", true}, // 非法量词
	}
	for _, c := range cases {
		s := Setting{Key: SettingKeyModelFilter, Value: c.value}
		err := s.Validate()
		if (err != nil) != c.wantErr {
			t.Errorf("Validate(model_filter=%q) err = %v, wantErr = %t", c.value, err, c.wantErr)
		}
	}
}
