package dao

import (
	"app/tables/manager"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RobotPolicyKey        = "gogame:robot_policy"
	RobotPolicyNotifyChan = "gogame:robot_policy:notify"

	RobotModeOn      = "on"
	RobotModeOff     = "off"
	RobotModeInherit = "inherit"
)

// A slower admin request must not overwrite a newer policy already in Redis.
var publishRobotPolicy = redis.NewScript(`
local raw = redis.call('GET', KEYS[1])
if raw then
  if raw == ARGV[1] then return 0 end
  local ok, current = pcall(cjson.decode, raw)
  if ok and type(current) == 'table' and type(current.version) == 'number'
    and current.version > tonumber(ARGV[2]) then return 0 end
end
redis.call('SET', KEYS[1], ARGV[1])
redis.call('PUBLISH', ARGV[3], ARGV[2])
return 1
`)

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
	Agents     map[string]string     `json:"agents"`
	Version    int                   `json:"version"`
	UpdatedAt  int64                 `json:"updatedAt"`
	UpdatedBy  string                `json:"updatedBy"`
}

func DefaultRobotPolicy() *RobotPolicy {
	// First Redis init defaults to on so local stacks get bots without admin.
	// Production should set mode via NewAdmin 「机器人开关」.
	return &RobotPolicy{
		Mode:  RobotModeOn,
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
		Agents:    make(map[string]string),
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
	var row manager.PoolConfig
	db := Mysql().Manager
	err := db.Where("`key` = ?", RobotPolicyKey).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// Keep a preexisting policy when upgrading an installation with only a Redis copy.
		err = db.Transaction(func(tx *gorm.DB) error {
			return lockRobotPolicy(tx, &row)
		})
	}
	if err != nil {
		return nil, err
	}
	policy, err := decodeRobotPolicy(row.Value)
	if err != nil {
		return nil, err
	}
	if err := syncRobotPolicy(row.Value, policy.Version); err != nil {
		return nil, err
	}
	return policy, nil
}

func lockRobotPolicy(tx *gorm.DB, row *manager.PoolConfig) error {
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("`key` = ?", RobotPolicyKey).First(row).Error
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	raw, err := RedisIns().Client.Get(context.Background(), RobotPolicyKey).Result()
	if err != nil && err != redis.Nil {
		return err
	}
	if raw == "" {
		value, err := json.Marshal(DefaultRobotPolicy())
		if err != nil {
			return err
		}
		raw = string(value)
	}
	*row = manager.PoolConfig{Key: RobotPolicyKey, Value: raw}
	return tx.Create(row).Error
}

func decodeRobotPolicy(raw string) (*RobotPolicy, error) {
	policy := &RobotPolicy{}
	if err := json.Unmarshal([]byte(raw), policy); err != nil {
		return nil, fmt.Errorf("decode %s: %w", RobotPolicyKey, err)
	}
	if policy.Agents == nil {
		policy.Agents = make(map[string]string)
	}
	return policy, nil
}

func syncRobotPolicy(raw string, version int) error {
	err := publishRobotPolicy.Run(context.Background(), RedisIns().Client, []string{RobotPolicyKey},
		raw, strconv.Itoa(version), RobotPolicyNotifyChan).Err()
	if err != nil {
		return fmt.Errorf("sync %s to Redis: %w", RobotPolicyKey, err)
	}
	return nil
}

// UpdateRobotPolicy edits one scope at a time so concurrent changes to other agents are retained.
func UpdateRobotPolicy(agentID int64, mode, updatedBy string) (*RobotPolicy, error) {
	var policy *RobotPolicy
	var row manager.PoolConfig
	err := Mysql().Manager.Transaction(func(tx *gorm.DB) error {
		if err := lockRobotPolicy(tx, &row); err != nil {
			return err
		}
		var err error
		policy, err = decodeRobotPolicy(row.Value)
		if err != nil {
			return err
		}
		if agentID == 0 {
			policy.Mode = mode
		} else {
			key := strconv.FormatInt(agentID, 10)
			if mode == RobotModeInherit {
				delete(policy.Agents, key)
			} else {
				policy.Agents[key] = mode
			}
		}
		policy.Version++
		policy.UpdatedAt = time.Now().Unix()
		policy.UpdatedBy = updatedBy
		value, err := json.Marshal(policy)
		if err != nil {
			return err
		}
		row.Value = string(value)
		return tx.Model(&row).Update("value", row.Value).Error
	})
	if err != nil {
		return nil, err
	}
	if err := syncRobotPolicy(row.Value, policy.Version); err != nil {
		return nil, err
	}
	return policy, nil
}
