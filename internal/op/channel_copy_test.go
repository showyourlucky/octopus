package op

import (
	"reflect"
	"testing"

	"github.com/bestruirui/octopus/internal/model"
)

// fillChannelWithDistinctValues 给渠道的每个字段填一个非零值，用于覆盖性断言。
// 用反射而不是手写 28 个字段字面量，是为了将来给 Channel 加字段时这份基线自动跟上。
func fillChannelWithDistinctValues(t *testing.T, channel *model.Channel) {
	t.Helper()
	value := reflect.ValueOf(channel).Elem()
	for i := 0; i < value.NumField(); i++ {
		field := value.Field(i)
		switch field.Kind() {
		case reflect.String:
			field.SetString(value.Type().Field(i).Name)
		case reflect.Bool:
			field.SetBool(true)
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			field.SetInt(7)
		case reflect.Float32, reflect.Float64:
			field.SetFloat(7)
		case reflect.Ptr:
			// 只给 *string 造值；*StatsChannel 这类嵌套结构不在复制范围，留空指针即可
			ptr := reflect.New(field.Type().Elem())
			if field.Type().Elem().Kind() == reflect.String {
				ptr.Elem().SetString(value.Type().Field(i).Name)
			}
			field.Set(ptr)
		case reflect.Slice:
			slice := reflect.MakeSlice(field.Type(), 1, 1)
			field.Set(slice)
		case reflect.Struct:
			// StatsChannel 这类嵌套结构不在复制范围内，留空即可
		default:
			t.Fatalf("新增字段 %s 的类型 %s 未在测试基线中覆盖，请补充分支", value.Type().Field(i).Name, field.Kind())
		}
	}
}

// TestBuildChannelCopyCoversAllFields 守门「复制时漏字段」：
// 除 ID / Name / Keys / Stats / Enabled 外，Channel 的每个字段都必须从源渠道复制到副本。
// 只要有人给 Channel 加了新字段却忘了在 buildChannelCopy 里同步，这里就会失败。
// 除 ID / Name / Keys / Stats 外，Channel 的每个字段都必须从源渠道复制到副本。
// 只要有人给 Channel 加了新字段却忘了在 buildChannelCopy 里同步，这里就会失败。
func TestBuildChannelCopyCoversAllFields(t *testing.T) {
	src := &model.Channel{}
	fillChannelWithDistinctValues(t, src)

	dst := buildChannelCopy(src, "副本名称")

	if dst.Name != "副本名称" {
		t.Fatalf("副本名称 = %q, want 副本名称", dst.Name)
	}
	if dst.ID != 0 {
		t.Fatalf("副本不应带源 ID，got %d", dst.ID)
	}
	if dst.Stats != nil {
		t.Fatal("副本不应带源统计")
	}

	// 副本必须落在「未启用」状态：源渠道的启用状态不参与复制。
	// fillChannelWithDistinctValues 会把源渠道的 Enabled 置为 true，正好能守住这条规则。
	if dst.Enabled {
		t.Error("副本必须以未启用状态创建，不能继承源渠道的启用状态")
	}

	// 这几个字段有专门规则，单独断言，不参与逐字段比较
	skip := map[string]bool{"ID": true, "Name": true, "Keys": true, "Stats": true, "Enabled": true}

	srcValue := reflect.ValueOf(src).Elem()
	dstValue := reflect.ValueOf(dst).Elem()
	for i := 0; i < srcValue.NumField(); i++ {
		fieldName := srcValue.Type().Field(i).Name
		if skip[fieldName] {
			continue
		}
		if !reflect.DeepEqual(dstValue.Field(i).Interface(), srcValue.Field(i).Interface()) {
			t.Errorf("复制遗漏字段 %s：副本 %v，源 %v", fieldName, dstValue.Field(i).Interface(), srcValue.Field(i).Interface())
		}
	}
}

// TestBuildChannelCopyResetsKeyRuntimeState 守门 Key 的复制规则：
// 凭据、备注、启用状态保留，运行期统计清零，自动禁用的 Key 在副本里重新启用。
func TestBuildChannelCopyResetsKeyRuntimeState(t *testing.T) {
	src := &model.Channel{
		Name: "源渠道",
		Keys: []model.ChannelKey{
			{
				ID:               11,
				ChannelID:        5,
				Enabled:          true,
				ChannelKey:       "sk-normal",
				StatusCode:       429,
				LastUseTimeStamp: 1700000000,
				TotalCost:        1.23,
				Remark:           "正常 Key",
			},
			{
				// 被自动禁用的 Key：副本里必须重新启用，否则 AutoBanCount 归零后再也不会被自动启用扫描器命中
				ID:           12,
				ChannelID:    5,
				Enabled:      false,
				ChannelKey:   "sk-autobanned",
				AutoBanCount: 3,
				DisabledAt:   1700000100,
				Remark:       "自动禁用",
			},
			{
				// 人工禁用的 Key：副本里保持禁用
				ID:         13,
				ChannelID:  5,
				Enabled:    false,
				ChannelKey: "sk-manual-off",
				Remark:     "人工禁用",
			},
		},
	}

	dst := buildChannelCopy(src, "副本")
	if len(dst.Keys) != 3 {
		t.Fatalf("副本 Key 数 = %d, want 3", len(dst.Keys))
	}
	for i, key := range dst.Keys {
		if key.ID != 0 || key.ChannelID != 0 {
			t.Fatalf("第 %d 个 Key 不应带源 ID/ChannelID：%+v", i, key)
		}
		if key.StatusCode != 0 || key.LastUseTimeStamp != 0 || key.TotalCost != 0 ||
			key.AutoBanCount != 0 || key.DisabledAt != 0 {
			t.Fatalf("第 %d 个 Key 的运行期状态未清零：%+v", i, key)
		}
		if key.ChannelKey != src.Keys[i].ChannelKey || key.Remark != src.Keys[i].Remark {
			t.Fatalf("第 %d 个 Key 的凭据/备注应保留：%+v", i, key)
		}
	}
	if !dst.Keys[0].Enabled {
		t.Error("原本启用的 Key 副本里应保持启用")
	}
	if !dst.Keys[1].Enabled {
		t.Error("被自动禁用的 Key 副本里应重新启用")
	}
	if dst.Keys[2].Enabled {
		t.Error("人工禁用的 Key 副本里应保持禁用")
	}
}

// TestBuildChannelCopyDoesNotShareBackingArrays 守门切片/指针共享：
// 改副本不能影响源渠道，否则编辑一个渠道会悄悄改掉另一个。
func TestBuildChannelCopyDoesNotShareBackingArrays(t *testing.T) {
	paramOverride := "temperature=0"
	src := &model.Channel{
		Name:          "源渠道",
		BaseUrls:      []model.BaseUrl{{URL: "https://a.example", Delay: 1}},
		CustomHeader:  []model.CustomHeader{{HeaderKey: "x-a", HeaderValue: "1"}},
		ParamOverride: &paramOverride,
	}

	dst := buildChannelCopy(src, "副本")

	dst.BaseUrls[0].URL = "https://b.example"
	dst.CustomHeader[0].HeaderValue = "2"
	*dst.ParamOverride = "temperature=1"

	if src.BaseUrls[0].URL != "https://a.example" {
		t.Errorf("BaseUrls 底层数组被共享：%q", src.BaseUrls[0].URL)
	}
	if src.CustomHeader[0].HeaderValue != "1" {
		t.Errorf("CustomHeader 底层数组被共享：%q", src.CustomHeader[0].HeaderValue)
	}
	if *src.ParamOverride != "temperature=0" {
		t.Errorf("ParamOverride 指针被共享：%q", *src.ParamOverride)
	}
}
