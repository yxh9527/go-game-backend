package tables

import (
	"app/esindex"
	"app/tables/gogame"
	"app/tables/manager"
	"app/tables/player"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"
)

type poolConfigItem struct {
	Min        string `json:"min"`
	Normal     string `json:"normal"`
	Max        string `json:"max"`
	NormalRate string `json:"normalRate"`
	MinRate    string `json:"minRate"`
	MaxRate    string `json:"maxRate"`
	Control    string `json:"control"`
	Revenue    string `json:"revenue"`
	Base       string `json:"base"`
}

type poolConfigValue struct {
	Symbol string                    `json:"symbol"`
	Name   string                    `json:"name"`
	NameZH string                    `json:"nameZH"`
	GameID int                       `json:"gameId"`
	Pool   map[string]poolConfigItem `json:"pool"`
}

// 初始化数据库结构
func InitMysqlDb(m, p *gorm.DB) {
	if !m.Migrator().HasTable(&manager.MsgType{}) {
		m.AutoMigrate(&manager.MsgType{})
		mt := []*manager.MsgType{
			{Id: 1, Title: "游戏公告", Class: 1},
			{Id: 2, Title: "维护公告", Class: 1},
			{Id: 3, Title: "管理消息", Class: 2},
		}
		m.Create(mt)
	}
	if !m.Migrator().HasTable(&manager.SystemConf{}) {
		m.AutoMigrate(&manager.SystemConf{})
		sc := []*manager.SystemConf{
			{Id: 1, SystemState: 1},
		}
		m.Create(sc)
	}

	if !m.Migrator().HasTable(&manager.SystemUser{}) {
		m.AutoMigrate(&manager.SystemUser{})
		su := []*manager.SystemUser{
			{Id: 1, Account: "admin1030", Password: "e10adc3949ba59abbe56e057f20f883e", UType: 1, AgentId: 0, UName: "", CreateTime: time.Now().Unix(), IsForzen: 0},
		}
		m.Create(su)
	}
	if !m.Migrator().HasTable(&manager.GameType{}) {
		m.AutoMigrate(&manager.GameType{})
	}
	{
		var gameTypes []manager.GameType
		m.Find(&gameTypes)
		typeNames := make(map[string]bool, len(gameTypes))
		for _, gt := range gameTypes {
			typeNames[gt.Name] = true
		}
		for _, name := range []string{"slots", "normal", "hundred"} {
			if !typeNames[name] {
				m.Create(&manager.GameType{Name: name})
			}
		}
	}
	if !m.Migrator().HasTable(&manager.Game{}) {
		m.AutoMigrate(&manager.Game{})
	}
	if err := gogame.MigrateGameRoutes(m); err != nil {
		panic(err)
	}
	// Seed missing game-server routes without overwriting operator-managed rows.
	{
		var gameTypes []manager.GameType
		m.Find(&gameTypes)
		typeByName := make(map[string]int, len(gameTypes))
		for _, gt := range gameTypes {
			typeByName[gt.Name] = int(gt.Id)
		}
		var existing []int
		m.Model(&manager.Game{}).Pluck("number", &existing)
		existingNumbers := make(map[int]bool, len(existing))
		for _, number := range existing {
			existingNumbers[number] = true
		}
		now := int(time.Now().Unix())
		games := make([]*manager.Game, 0)
		for _, seed := range GameServerSeeds() {
			if existingNumbers[seed.Number] || typeByName[seed.TypeName] == 0 {
				continue
			}
			clientGameType, roomType := seed.ClientGameType, seed.RoomType
			games = append(games, &manager.Game{
				Number: seed.Number, Name: seed.Symbol, NameZH: seed.NameZH, ConfName: seed.Symbol,
				GameClass: 1, GameType: typeByName[seed.TypeName], ClientGameType: &clientGameType, RoomType: &roomType,
				LimitTime: "10", IsFrozen: 0, State: 1, CreateTime: now, UpdateTime: now,
				Weight: 0, ShowType: 1, IsShow: 1,
			})
		}
		if len(games) > 0 {
			m.Create(games)
		}
	}
	if !m.Migrator().HasTable(&manager.PoolConfig{}) {
		m.AutoMigrate(&manager.PoolConfig{})
		var games []manager.Game
		m.Find(&games)

		poolConfigs := make([]*manager.PoolConfig, 0, len(games))
		for _, game := range games {
			value, err := json.Marshal(poolConfigValue{
				Symbol: game.ConfName,
				Name:   game.ConfName,
				NameZH: game.NameZH,
				GameID: game.Number,
				Pool: map[string]poolConfigItem{
					"1": {
						Min:        "300",
						Normal:     "900",
						Max:        "3000",
						NormalRate: "0.99",
						MinRate:    "0.99",
						MaxRate:    "0.99",
						Control:    "1",
						Revenue:    "0.03",
						Base:       "0",
					},
				},
			})
			if err != nil {
				panic(err)
			}

			poolConfigs = append(poolConfigs, &manager.PoolConfig{
				Key:   esindex.ConfigKey("pool", game.ConfName),
				Value: string(value),
			})
		}
		poolConfigs = append(poolConfigs, &manager.PoolConfig{
			Key:   esindex.ConfigKey("currency"),
			Value: "{\"currency\":{\"CNY\":1,\"USD\":7.2,\"EUR\":7.8,\"INR\":0.085,\"USDT\":7.2,\"BRL\":1.42,\"HK\":0.92,\"JPY\":0.045,\"MXN\":0.43,\"IDR\":0.0005,\"MYR\":1.5,\"PHP\":0.13,\"SGD\":5.4,\"VND\":0.0003,\"THB\":0.2,\"KRW\":0.005}}",
		})
		poolConfigs = append(poolConfigs, &manager.PoolConfig{
			Key:   esindex.ConfigKey("ctrl", "default"),
			Value: "{\"award_config\":[{\"id\":1,\"name\":\"single\",\"min\":\"0\",\"max\":\"0\",\"pool_odds\":[{\"odds\":\"45\",\"multiple\":\"10\"},{\"odds\":\"50\",\"multiple\":\"20\"},{\"odds\":\"60\",\"multiple\":\"40\"}]},{\"id\":2,\"name\":\"default\",\"min\":\"2\",\"max\":\"5\",\"pool_odds\":[{\"odds\":\"95\",\"multiple\":\"80\"},{\"odds\":\"97\",\"multiple\":\"100\"},{\"odds\":\"98\",\"multiple\":\"120\"}]},{\"id\":3,\"name\":\"0-10\",\"min\":\"0\",\"max\":\"10\",\"pool_odds\":[{\"odds\":\"95\",\"multiple\":\"90\"},{\"odds\":\"95\",\"multiple\":\"120\"},{\"odds\":\"97\",\"multiple\":\"150\"}]},{\"id\":4,\"name\":\"10-35\",\"min\":\"10\",\"max\":\"35\",\"pool_odds\":[{\"odds\":\"65\",\"multiple\":\"50\"},{\"odds\":\"80\",\"multiple\":\"90\"},{\"odds\":\"88\",\"multiple\":\"130\"}]},{\"id\":5,\"name\":\"35-100\",\"min\":\"35\",\"max\":\"100\",\"pool_odds\":[{\"odds\":\"60\",\"multiple\":\"50\"},{\"odds\":\"80\",\"multiple\":\"70\"},{\"odds\":\"90\",\"multiple\":\"120\"}]},{\"id\":6,\"name\":\"-25-0\",\"min\":\"-25\",\"max\":\"0\",\"pool_odds\":[{\"odds\":\"90\",\"multiple\":\"50\"},{\"odds\":\"90\",\"multiple\":\"90\"},{\"odds\":\"95\",\"multiple\":\"150\"}]},{\"id\":7,\"name\":\"-50--25\",\"min\":\"-50\",\"max\":\"-25\",\"pool_odds\":[{\"odds\":\"90\",\"multiple\":\"50\"},{\"odds\":\"95\",\"multiple\":\"120\"},{\"odds\":\"98\",\"multiple\":\"150\"}]},{\"id\":8,\"name\":\"-100--50\",\"min\":\"-100\",\"max\":\"-50\",\"pool_odds\":[{\"odds\":\"90\",\"multiple\":\"120\"},{\"odds\":\"95\",\"multiple\":\"150\"},{\"odds\":\"99\",\"multiple\":\"180\"}]}],\"gameId\":0,\"symbol\":\"\"}",
		})
		poolConfigs = append(poolConfigs, &manager.PoolConfig{
			Key:   esindex.ConfigKey("autoCtrl"),
			Value: "[{\"totalEffect\":\"999999\",\"totalProfLoss\":\"500000\",\"totalProfLossRate\":\"60\",\"controlRate\":\"50\",\"score\":\"100000\"}]",
		})
		poolConfigs = append(poolConfigs, &manager.PoolConfig{
			Key:   esindex.ConfigKey("system"),
			Value: "{\"game_url\":[\"http://127.0.0.1:9700\"],\"replays\":[\"\"]}",
		})
		m.Create(poolConfigs)
	}
	//manager
	m.AutoMigrate(&manager.Agent{},
		&manager.AgentConfig{},
		&manager.AgentGame{},
		&manager.AgentGameConf{},
		&manager.ApiConfig{},
		&manager.Feedback{},
		&manager.GameDataHour{},
		&manager.GameDataSummary{},
		&manager.Log{},
		&manager.Msg{},
		&manager.MsgType{},
		&manager.PoolConfig{},
		&manager.PlayerDataHour{},
		&manager.PlayerDataSummary{},
		&manager.PlayerProRank{},
		&manager.ProfitLoos{},
		&manager.Statistics{},
		&manager.SystemUserMsg{},
		&manager.User{},
		&manager.Web{},
		&manager.UserScoreLog{},
	)
	//player
	p.AutoMigrate(
		&player.Player{},
	)

	m.AutoMigrate(gogame.ManagerModels()...)
	p.AutoMigrate(gogame.PlayerModels()...)
	p.AutoMigrate(&gogame.ScratchTicketStorage{})
	gogame.SeedIfEmpty(m, p)
	seedMissingGamePoolLevels(m)
}

func defaultPoolConfigItem() poolConfigItem {
	return poolConfigItem{
		Min: "300", Normal: "900", Max: "3000", NormalRate: "0.99",
		MinRate: "0.99", MaxRate: "0.99", Control: "1", Revenue: "0.03", Base: "0",
	}
}

func seedMissingGamePoolLevels(m *gorm.DB) {
	var games []manager.Game
	if err := m.Find(&games).Error; err != nil {
		panic(err)
	}

	gamesByNumber := make(map[uint32]manager.Game, len(games))
	for _, game := range games {
		if game.Number <= 0 || uint64(game.Number) > uint64(^uint32(0)) ||
			game.ClientGameType == nil || game.RoomType == nil || game.ConfName == "" {
			continue
		}
		gamesByNumber[uint32(game.Number)] = game
	}

	var rooms []gogame.RoomConfig
	if err := m.Where("game_number IS NOT NULL OR finance_level IS NOT NULL").Find(&rooms).Error; err != nil {
		panic(err)
	}
	levelsByGame := make(map[uint32]map[uint32]bool)
	seenFinanceKeys := make(map[string]bool)
	for _, room := range rooms {
		if room.GameNumber == nil || room.FinanceLevel == nil || *room.GameNumber == 0 || *room.FinanceLevel == 0 {
			panic("gg_room_config has an invalid game_number/finance_level")
		}
		if _, exists := gamesByNumber[*room.GameNumber]; !exists {
			panic(fmt.Sprintf("gg_room_config references missing gp_game.number %d", *room.GameNumber))
		}
		financeKey := fmt.Sprintf("%d:%d", *room.GameNumber, *room.FinanceLevel)
		if seenFinanceKeys[financeKey] {
			panic("duplicate gg_room_config game_number/finance_level: " + financeKey)
		}
		seenFinanceKeys[financeKey] = true
		if levelsByGame[*room.GameNumber] == nil {
			levelsByGame[*room.GameNumber] = make(map[uint32]bool)
		}
		levelsByGame[*room.GameNumber][*room.FinanceLevel] = true
	}

	for number, game := range gamesByNumber {
		key := esindex.ConfigKey("pool", game.ConfName)
		var existing []manager.PoolConfig
		if err := m.Where("`key` = ?", key).Limit(2).Find(&existing).Error; err != nil {
			panic(err)
		}
		if len(existing) > 1 {
			panic("duplicate pool configuration key: " + key)
		}

		value := make(map[string]json.RawMessage)
		pool := make(map[string]json.RawMessage)
		missing := len(existing) == 0
		if missing {
			metadata := map[string]any{
				"symbol": game.ConfName,
				"name":   game.ConfName,
				"nameZH": game.NameZH,
				"gameId": game.Number,
			}
			for field, item := range metadata {
				encoded, err := json.Marshal(item)
				if err != nil {
					panic(err)
				}
				value[field] = encoded
			}
		} else {
			if err := json.Unmarshal([]byte(existing[0].Value), &value); err != nil {
				panic(fmt.Errorf("decode pool configuration %s: %w", key, err))
			}
			if value == nil {
				value = make(map[string]json.RawMessage)
			}
			if raw := value["pool"]; len(raw) > 0 {
				if err := json.Unmarshal(raw, &pool); err != nil {
					panic(fmt.Errorf("decode pool levels %s: %w", key, err))
				}
			}
		}

		levels := levelsByGame[number]
		if len(levels) == 0 {
			levels = map[uint32]bool{1: true}
		}
		levels[1] = true
		defaultItem, err := json.Marshal(defaultPoolConfigItem())
		if err != nil {
			panic(err)
		}
		if levelOne, exists := pool["1"]; exists {
			defaultItem = levelOne
		}

		changed := missing
		for level := range levels {
			levelKey := strconv.FormatUint(uint64(level), 10)
			if _, exists := pool[levelKey]; exists {
				continue
			}
			pool[levelKey] = defaultItem
			changed = true
		}
		if !changed {
			continue
		}

		encodedPool, err := json.Marshal(pool)
		if err != nil {
			panic(err)
		}
		value["pool"] = encodedPool
		encodedValue, err := json.Marshal(value)
		if err != nil {
			panic(err)
		}
		if missing {
			if err := m.Create(&manager.PoolConfig{Key: key, Value: string(encodedValue)}).Error; err != nil {
				panic(err)
			}
		} else if err := m.Model(&manager.PoolConfig{}).Where("`key` = ?", key).Update("value", string(encodedValue)).Error; err != nil {
			panic(err)
		}
	}
}
