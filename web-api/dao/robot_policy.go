package dao

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
)

const (
	RobotPolicyKey        = "gogame:robot_policy"
	RobotPolicyNotifyChan = "gogame:robot_policy:notify"
)

type RobotPolicyNonHundred struct {
	Seating           string `json:"seating"`
	MaxHumansPerTable int    `json:"maxHumansPerTable"`
	BotFill           string `json:"botFill"`
}

type RobotPolicyHundred struct {
	BotsEnabled bool `json:"botsEnabled"`
}

type RobotPolicyExemptions struct {
	MTT bool `json:"mtt"`
}

type RobotPolicy struct {
	Mode       string                `json:"mode"`
	Scope      string                `json:"scope"`
	NonHundred RobotPolicyNonHundred `json:"nonHundred"`
	Hundred    RobotPolicyHundred    `json:"hundred"`
	Exemptions RobotPolicyExemptions `json:"exemptions"`
	Version    int                   `json:"version"`
	UpdatedAt  int64                 `json:"updatedAt"`
	UpdatedBy  string                `json:"updatedBy"`
}

func DefaultRobotPolicy() *RobotPolicy {
	// First Redis init defaults to on so local stacks get bots without admin.
	// Production should set mode via NewAdmin 「机器人开关」.
	return &RobotPolicy{
		Mode:  "on",
		Scope: "global",
		NonHundred: RobotPolicyNonHundred{
			Seating:           "one_human_n_bots",
			MaxHumansPerTable: 1,
			BotFill:           "to_min_people",
		},
		Hundred: RobotPolicyHundred{
			BotsEnabled: true,
		},
		Exemptions: RobotPolicyExemptions{
			MTT: true,
		},
		Version:   1,
		UpdatedAt: 0,
		UpdatedBy: "",
	}
}

func InitRobotPolicy() error {
	_, err := LoadRobotPolicy()
	return err
}

func LoadRobotPolicy() (*RobotPolicy, error) {
	ctx := context.Background()
	raw, err := RedisIns().Client.Get(ctx, RobotPolicyKey).Result()
	if err == nil && raw != "" {
		policy := &RobotPolicy{}
		if unmarshalErr := json.Unmarshal([]byte(raw), policy); unmarshalErr != nil {
			return nil, fmt.Errorf("decode %s: %w", RobotPolicyKey, unmarshalErr)
		}
		return policy, nil
	}
	if err != nil && err != redis.Nil {
		return nil, fmt.Errorf("read %s: %w", RobotPolicyKey, err)
	}

	policy := DefaultRobotPolicy()
	value, err := json.Marshal(policy)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", RobotPolicyKey, err)
	}
	if err := UpsertPoolConfig(RobotPolicyKey, string(value)); err != nil {
		return nil, fmt.Errorf("persist %s: %w", RobotPolicyKey, err)
	}
	if err := RedisIns().Client.Set(ctx, RobotPolicyKey, value, 0).Err(); err != nil {
		return nil, fmt.Errorf("initialize %s: %w", RobotPolicyKey, err)
	}
	zap.L().Info("initialized robot policy", zap.String("mode", policy.Mode), zap.Int("version", policy.Version))
	return policy, nil
}

func SaveRobotPolicy(policy *RobotPolicy, updatedBy string) (*RobotPolicy, error) {
	if policy == nil {
		policy = DefaultRobotPolicy()
	}
	policy.Version++
	policy.UpdatedAt = time.Now().Unix()
	policy.UpdatedBy = updatedBy

	value, err := json.Marshal(policy)
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", RobotPolicyKey, err)
	}
	if err := UpsertPoolConfig(RobotPolicyKey, string(value)); err != nil {
		return nil, fmt.Errorf("persist %s: %w", RobotPolicyKey, err)
	}
	if err := RedisIns().Client.Set(context.Background(), RobotPolicyKey, value, 0).Err(); err != nil {
		return nil, fmt.Errorf("write redis %s: %w", RobotPolicyKey, err)
	}
	if err := RedisIns().Publish(RobotPolicyNotifyChan, strconv.Itoa(policy.Version)); err != nil {
		zap.L().Error("publish robot policy notify failed", zap.Error(err), zap.Int("version", policy.Version))
		return nil, fmt.Errorf("publish %s: %w", RobotPolicyNotifyChan, err)
	}
	return policy, nil
}
