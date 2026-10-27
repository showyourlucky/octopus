package op

import (
	"context"
	"errors"
	"testing"

	"github.com/bestruirui/octopus/internal/model"
)

// 查重发生在数据库访问之前，纯缓存即可验证竞态守卫。

func TestAPIKeyCreateRejectsDuplicateCustomValue(t *testing.T) {
	apiKeyCache.Set(1, model.APIKey{ID: 1, Name: "a", APIKey: "sk-custom-dup"})
	apiKeyIDMap.Set("sk-custom-dup", 1)
	t.Cleanup(func() {
		apiKeyCache.Del(1)
		apiKeyIDMap.Del("sk-custom-dup")
	})

	err := APIKeyCreate(&model.APIKey{Name: "dup", APIKey: "sk-custom-dup"}, context.Background())
	if !errors.Is(err, ErrAPIKeyExists) {
		t.Fatalf("APIKeyCreate() error = %v, want ErrAPIKeyExists", err)
	}
}

func TestAPIKeyUpdateRejectsValueOfOtherKey(t *testing.T) {
	apiKeyCache.Set(1, model.APIKey{ID: 1, Name: "a", APIKey: "sk-a"})
	apiKeyCache.Set(2, model.APIKey{ID: 2, Name: "b", APIKey: "sk-b"})
	apiKeyIDMap.Set("sk-a", 1)
	apiKeyIDMap.Set("sk-b", 2)
	t.Cleanup(func() {
		apiKeyCache.Del(1)
		apiKeyCache.Del(2)
		apiKeyIDMap.Del("sk-a")
		apiKeyIDMap.Del("sk-b")
	})

	err := APIKeyUpdate(&model.APIKey{ID: 1, Name: "a", APIKey: "sk-b"}, context.Background())
	if !errors.Is(err, ErrAPIKeyExists) {
		t.Fatalf("APIKeyUpdate() error = %v, want ErrAPIKeyExists", err)
	}
}
