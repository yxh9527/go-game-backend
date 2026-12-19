package dao

import (
	"sync"

	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

// NewRedisDaoWithClient 测试用：用已有客户端构造 RedisDao。
func NewRedisDaoWithClient(cli redis.UniversalClient) *RedisDao {
	return &RedisDao{cli: cli}
}

// SetRedisDaoForTest 测试用：替换进程内 Redis 单例。
func SetRedisDaoForTest(rd *RedisDao) {
	redisDao = rd
}

// SetCacheInsForTest 测试用：替换进程内奖池缓存单例，返回恢复函数。
func SetCacheInsForTest(gcm *GameCacheMgr) (restore func()) {
	prev := gameCache
	gameCache = gcm
	return func() { gameCache = prev }
}

// NewGameCacheMgrForTest 测试用：空奖池缓存。
func NewGameCacheMgrForTest() *GameCacheMgr {
	return &GameCacheMgr{
		lock:          &sync.RWMutex{},
		agents:        map[int64]*AgentData{},
		ctrlThreshold: decimal.NewFromInt(100000),
	}
}
