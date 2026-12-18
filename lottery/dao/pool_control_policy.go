package dao

import (
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	PoolControlPolicyKey        = "gogame:pool_control_policy"
	PoolControlPolicyNotifyChan = "gogame:pool_control_policy:notify"

	PoolControlModeEnforce = "enforce"
	PoolControlModeShadow  = "shadow"

	poolControlPolicyCacheTTL = 5 * time.Second
)

// PoolControlPolicy 按代理池控灰度：默认 enforce，可对个别代理开 shadow。
type PoolControlPolicy struct {
	DefaultMode string            `json:"defaultMode"`
	Agents      map[string]string `json:"agents"`
	Version     int               `json:"version"`
	UpdatedAt   int64             `json:"updatedAt"`
	UpdatedBy   string            `json:"updatedBy"`
}

var (
	poolControlPolicyMu       sync.RWMutex
	poolControlPolicyCache    *PoolControlPolicy
	poolControlPolicyLoadedAt time.Time
)

func DefaultPoolControlPolicy() *PoolControlPolicy {
	return &PoolControlPolicy{
		DefaultMode: PoolControlModeEnforce,
		Agents:      map[string]string{},
		Version:     1,
		UpdatedAt:   0,
		UpdatedBy:   "",
	}
}

func normalizePoolControlMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case PoolControlModeShadow:
		return PoolControlModeShadow
	default:
		return PoolControlModeEnforce
	}
}

// LoadPoolControlPolicy 读 Redis（带进程内 TTL cache）。无配置 / 读失败 → 默认 enforce。
func LoadPoolControlPolicy() *PoolControlPolicy {
	now := time.Now()
	poolControlPolicyMu.RLock()
	if poolControlPolicyCache != nil && now.Sub(poolControlPolicyLoadedAt) < poolControlPolicyCacheTTL {
		cached := clonePoolControlPolicy(poolControlPolicyCache)
		poolControlPolicyMu.RUnlock()
		return cached
	}
	poolControlPolicyMu.RUnlock()

	policy := fetchPoolControlPolicyFromRedis()
	poolControlPolicyMu.Lock()
	poolControlPolicyCache = policy
	poolControlPolicyLoadedAt = now
	poolControlPolicyMu.Unlock()
	return clonePoolControlPolicy(policy)
}

func fetchPoolControlPolicyFromRedis() *PoolControlPolicy {
	fallback := DefaultPoolControlPolicy()
	rd := RedisIns()
	if rd == nil || rd.cli == nil {
		return fallback
	}
	raw, err := rd.Get(PoolControlPolicyKey)
	if err != nil {
		if err != redis.Nil {
			zap.L().Warn("LoadPoolControlPolicy redis get failed, default enforce",
				zap.Error(err),
			)
		}
		return fallback
	}
	if strings.TrimSpace(raw) == "" {
		return fallback
	}
	policy := &PoolControlPolicy{}
	if err := json.Unmarshal([]byte(raw), policy); err != nil {
		zap.L().Warn("LoadPoolControlPolicy decode failed, default enforce",
			zap.Error(err),
		)
		return fallback
	}
	policy.DefaultMode = normalizePoolControlMode(policy.DefaultMode)
	if policy.Agents == nil {
		policy.Agents = map[string]string{}
	}
	for k, v := range policy.Agents {
		policy.Agents[k] = normalizePoolControlMode(v)
	}
	return policy
}

// AgentPoolControlMode 返回该代理的池控模式：enforce | shadow。失败默认 enforce。
func AgentPoolControlMode(agent uint32) string {
	policy := LoadPoolControlPolicy()
	if policy == nil {
		return PoolControlModeEnforce
	}
	key := strconv.FormatUint(uint64(agent), 10)
	if mode, ok := policy.Agents[key]; ok {
		return normalizePoolControlMode(mode)
	}
	return normalizePoolControlMode(policy.DefaultMode)
}

// InvalidatePoolControlPolicyCache 供 notify / 测试清空缓存。
func InvalidatePoolControlPolicyCache() {
	poolControlPolicyMu.Lock()
	poolControlPolicyCache = nil
	poolControlPolicyLoadedAt = time.Time{}
	poolControlPolicyMu.Unlock()
}

// SetPoolControlPolicyCacheForTest 仅测试：注入策略并刷新 TTL。
func SetPoolControlPolicyCacheForTest(policy *PoolControlPolicy) {
	poolControlPolicyMu.Lock()
	defer poolControlPolicyMu.Unlock()
	if policy == nil {
		poolControlPolicyCache = DefaultPoolControlPolicy()
	} else {
		poolControlPolicyCache = clonePoolControlPolicy(policy)
	}
	poolControlPolicyLoadedAt = time.Now()
}

func clonePoolControlPolicy(src *PoolControlPolicy) *PoolControlPolicy {
	if src == nil {
		return DefaultPoolControlPolicy()
	}
	dst := &PoolControlPolicy{
		DefaultMode: src.DefaultMode,
		Agents:      make(map[string]string, len(src.Agents)),
		Version:     src.Version,
		UpdatedAt:   src.UpdatedAt,
		UpdatedBy:   src.UpdatedBy,
	}
	for k, v := range src.Agents {
		dst.Agents[k] = v
	}
	return dst
}
