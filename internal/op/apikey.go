package op

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/bestruirui/octopus/internal/db"
	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/utils/cache"
)

var apiKeyCache = cache.New[int, model.APIKey](16)
var apiKeyIDMap = cache.New[string, int](16)

// ErrAPIKeyExists 表示创建/更新时提供了与其它 API Key 重复的自定义值。
var ErrAPIKeyExists = errors.New("API key already exists")

// apiKeyWriteMu 串行化「查重 + 写库」：api_key 列没有唯一索引，
// 并发的同值创建/更新会让内存里的 key→ID 映射互相覆盖，导致鉴权错乱。
// octopus 为单进程架构（key 缓存均在内存），进程内互斥即可关闭竞态窗口。
var apiKeyWriteMu sync.Mutex

func APIKeyCreate(key *model.APIKey, ctx context.Context) error {
	apiKeyWriteMu.Lock()
	defer apiKeyWriteMu.Unlock()

	key.ModelAccessType = model.NormalizeAPIKeyModelAccessType(key.ModelAccessType)
	if _, err := APIKeyGetByAPIKey(key.APIKey, ctx); err == nil {
		return ErrAPIKeyExists
	}
	if err := db.GetDB().WithContext(ctx).Create(key).Error; err != nil {
		return fmt.Errorf("failed to create API key: %w", err)
	}
	apiKeyCache.Set(key.ID, *key)
	apiKeyIDMap.Set(key.APIKey, key.ID)
	return nil
}

func APIKeyUpdate(key *model.APIKey, ctx context.Context) error {
	apiKeyWriteMu.Lock()
	defer apiKeyWriteMu.Unlock()

	existing, ok := apiKeyCache.Get(key.ID)
	if !ok {
		return fmt.Errorf("API key not found")
	}
	key.ModelAccessType = model.NormalizeAPIKeyModelAccessType(key.ModelAccessType)
	// 值留空表示保持不变；非空时去除首尾空白（与创建侧一致），
	// 否则粘贴带空格的值会原样入库，之后按可见的 key 值鉴权会查不到
	if trimmed := strings.TrimSpace(key.APIKey); trimmed == "" {
		key.APIKey = existing.APIKey
	} else {
		key.APIKey = trimmed
	}
	if key.APIKey != existing.APIKey {
		if _, err := APIKeyGetByAPIKey(key.APIKey, ctx); err == nil {
			return ErrAPIKeyExists
		}
	}
	if err := db.GetDB().WithContext(ctx).Save(key).Error; err != nil {
		return fmt.Errorf("failed to update API key: %w", err)
	}
	if key.APIKey != existing.APIKey {
		apiKeyIDMap.Del(existing.APIKey)
		apiKeyIDMap.Set(key.APIKey, key.ID)
	}
	apiKeyCache.Set(key.ID, *key)
	return nil
}

func APIKeyList(ctx context.Context) ([]model.APIKey, error) {
	keys := make([]model.APIKey, 0, apiKeyCache.Len())
	for _, apiKey := range apiKeyCache.GetAll() {
		keys = append(keys, apiKey)
	}
	return keys, nil
}

func APIKeyGet(id int, ctx context.Context) (model.APIKey, error) {
	apiKey, ok := apiKeyCache.Get(id)
	if !ok {
		return model.APIKey{}, fmt.Errorf("API key not found")
	}
	return apiKey, nil
}

func APIKeyGetByAPIKey(apiKey string, ctx context.Context) (model.APIKey, error) {
	id, ok := apiKeyIDMap.Get(apiKey)
	if !ok {
		return model.APIKey{}, fmt.Errorf("API key not found")
	}
	return APIKeyGet(id, ctx)
}

func APIKeyDelete(id int, ctx context.Context) error {
	k := model.APIKey{
		ID: id,
	}
	if err := StatsAPIKeyDel(id); err != nil {
		return fmt.Errorf("failed to delete stats API key: %v", err)
	}
	result := db.GetDB().WithContext(ctx).Delete(&k)
	if result.RowsAffected == 0 {
		return fmt.Errorf("API key not found")
	}
	if result.Error != nil {
		return fmt.Errorf("failed to delete API key: %w", result.Error)
	}
	apiKeyCache.Del(k.ID)
	apiKeyIDMap.Del(k.APIKey)
	return nil
}

func apiKeyRefreshCache(ctx context.Context) error {
	apiKeys := []model.APIKey{}
	if err := db.GetDB().WithContext(ctx).Find(&apiKeys).Error; err != nil {
		return err
	}
	for _, apiKey := range apiKeys {
		apiKeyCache.Set(apiKey.ID, apiKey)
		apiKeyIDMap.Set(apiKey.APIKey, apiKey.ID)
	}
	return nil
}
