package dao

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	PoolControlPolicyKey        = "gogame:pool_control_policy"
	PoolControlPolicyNotifyChan = "gogame:pool_control_policy:notify"

	PoolControlModeEnforce = "enforce"
	PoolControlModeShadow  = "shadow"
)

type PoolControlPolicy struct {
	DefaultMode string            `json:"defaultMode"`
	Agents      map[string]string `json:"agents"`
	Version     int               `json:"version"`
	UpdatedAt   int64             `json:"updatedAt"`
	UpdatedBy   string            `json:"updatedBy"`
}

func DefaultPoolControlPolicy() *PoolControlPolicy {
	return &PoolControlPolicy{
		DefaultMode: PoolControlModeEnforce,
		Agents:      map[string]string{},
		Version:     1,
		UpdatedAt:   0,
		UpdatedBy:   "",
	}
}

func NormalizePoolControlMode(mode string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case PoolControlModeEnforce:
		return PoolControlModeEnforce, true
	case PoolControlModeShadow:
		return PoolControlModeShadow, true
	default:
		return "", false
	}
}

func InitPoolControlPolicy() error {
	_, err := LoadPoolControlPolicy()
	return err
}

func LoadPoolControlPolicy() (*PoolControlPolicy, error) {
	ctx := context.Background()
	raw, err := RedisIns().Client.Get(ctx, PoolControlPolicyKey).Result()
	if err == nil && raw != "" {
		policy := &PoolControlPolicy{}
		if unmarshalErr := json.Unmarshal([]byte(raw), policy); unmarshalErr != nil {
			return nil, fmt.Errorf("decode %s: %w", PoolControlPolicyKey, unmarshalErr)
		}
		if policy.Agents == nil {
			policy.Agents = map[string]string{}
		}
		policy.DefaultMode, _ = NormalizePoolControlMode(policy.DefaultMode)
		if policy.DefaultMode == "" {
			policy.DefaultMode = PoolControlModeEnforce
		}
		return policy, nil
	}
	if err != nil && err != redis.Nil {
		return nil, fmt.Errorf("read %s: %w", PoolControlPolicyKey, err)
	}

	policy := DefaultPoolControlPolicy()
	value, err := json.Marshal(policy)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", PoolControlPolicyKey, err)
	}
	if err := UpsertPoolConfig(PoolControlPolicyKey, string(value)); err != nil {
		return nil, fmt.Errorf("persist %s: %w", PoolControlPolicyKey, err)
	}
	if err := RedisIns().Client.Set(ctx, PoolControlPolicyKey, value, 0).Err(); err != nil {
		return nil, fmt.Errorf("initialize %s: %w", PoolControlPolicyKey, err)
	}
	zap.L().Info("initialized pool control policy",
		zap.String("defaultMode", policy.DefaultMode),
		zap.Int("version", policy.Version),
	)
	return policy, nil
}

func SavePoolControlPolicy(policy *PoolControlPolicy, updatedBy string) (*PoolControlPolicy, error) {
	if policy == nil {
		policy = DefaultPoolControlPolicy()
	}
	mode, ok := NormalizePoolControlMode(policy.DefaultMode)
	if !ok {
		return nil, fmt.Errorf("invalid defaultMode")
	}
	policy.DefaultMode = mode
	if policy.Agents == nil {
		policy.Agents = map[string]string{}
	}
	normalizedAgents := make(map[string]string, len(policy.Agents))
	for k, v := range policy.Agents {
		agentKey := strings.TrimSpace(k)
		if agentKey == "" {
			continue
		}
		agentMode, modeOK := NormalizePoolControlMode(v)
		if !modeOK {
			return nil, fmt.Errorf("invalid mode for agent %s", agentKey)
		}
		normalizedAgents[agentKey] = agentMode
	}
	policy.Agents = normalizedAgents
	policy.Version++
	policy.UpdatedAt = time.Now().Unix()
	policy.UpdatedBy = updatedBy

	value, err := json.Marshal(policy)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", PoolControlPolicyKey, err)
	}
	if err := UpsertPoolConfig(PoolControlPolicyKey, string(value)); err != nil {
		return nil, fmt.Errorf("persist %s: %w", PoolControlPolicyKey, err)
	}
	if err := RedisIns().Client.Set(context.Background(), PoolControlPolicyKey, value, 0).Err(); err != nil {
		return nil, fmt.Errorf("write redis %s: %w", PoolControlPolicyKey, err)
	}
	if err := RedisIns().Publish(PoolControlPolicyNotifyChan, strconv.Itoa(policy.Version)); err != nil {
		zap.L().Error("publish pool control policy notify failed",
			zap.Error(err),
			zap.Int("version", policy.Version),
		)
		return nil, fmt.Errorf("publish %s: %w", PoolControlPolicyNotifyChan, err)
	}
	return policy, nil
}
