package tables

// GameSeedItem seeds one game-server room route into gp_game.
type GameSeedItem struct {
	Number         int
	NameZH         string
	Symbol         string
	TypeName       string
	ClientGameType uint32
	RoomType       uint32
}

// GameServerSeeds mirrors the modules and room types registered in
// game-server/src/games/catalog.js. Keep one row per distinct financial game variant so
// gp_game can publish the same routing catalogue consumed by the server.
func GameServerSeeds() []GameSeedItem {
	return []GameSeedItem{
		{Number: 91019, NameZH: "德州扑克", Symbol: "dzpk", TypeName: "normal", ClientGameType: 19, RoomType: 19},
		{Number: 91101, NameZH: "德州比赛", Symbol: "dzpk_mtt", TypeName: "normal", ClientGameType: 19, RoomType: 101},
		{Number: 91024, NameZH: "棋牌牛牛", Symbol: "qznn", TypeName: "normal", ClientGameType: 24, RoomType: 24},
		{Number: 91025, NameZH: "炸金花", Symbol: "ctjh", TypeName: "normal", ClientGameType: 21, RoomType: 25},
		{Number: 93001, NameZH: "dzpk critical", Symbol: "dzpk_critical", TypeName: "normal", ClientGameType: 19, RoomType: 19},
		{Number: 93002, NameZH: "dzpk aof", Symbol: "dzpk_aof", TypeName: "normal", ClientGameType: 19, RoomType: 19},
		{Number: 93003, NameZH: "baccarat communion", Symbol: "baccarat_communion", TypeName: "hundred", ClientGameType: 1002, RoomType: 58},
		{Number: 93004, NameZH: "baccarat fast", Symbol: "baccarat_fast", TypeName: "hundred", ClientGameType: 1002, RoomType: 58},
		{Number: 93005, NameZH: "baccarat open", Symbol: "baccarat_open", TypeName: "hundred", ClientGameType: 1002, RoomType: 58},
		{Number: 93006, NameZH: "baccarat vip", Symbol: "baccarat_vip", TypeName: "hundred", ClientGameType: 1002, RoomType: 58},
		{Number: 93007, NameZH: "dragon tiger communion", Symbol: "dragon_tiger_communion", TypeName: "hundred", ClientGameType: 1002, RoomType: 59},
		{Number: 93008, NameZH: "dragon tiger open", Symbol: "dragon_tiger_open", TypeName: "hundred", ClientGameType: 1002, RoomType: 59},
		{Number: 93009, NameZH: "dragon tiger vip", Symbol: "dragon_tiger_vip", TypeName: "hundred", ClientGameType: 1002, RoomType: 59},
		{Number: 93010, NameZH: "hundred holdem open3", Symbol: "hundred_holdem_open3", TypeName: "hundred", ClientGameType: 1002, RoomType: 50},
		{Number: 93011, NameZH: "hundred holdem open2", Symbol: "hundred_holdem_open2", TypeName: "hundred", ClientGameType: 1002, RoomType: 50},
		{Number: 93012, NameZH: "hundred holdem open1", Symbol: "hundred_holdem_open1", TypeName: "hundred", ClientGameType: 1002, RoomType: 50},
		{Number: 93013, NameZH: "hundred holdem hidden", Symbol: "hundred_holdem_hidden", TypeName: "hundred", ClientGameType: 1002, RoomType: 50},
		{Number: 93014, NameZH: "hundred zjh open21", Symbol: "hundred_zjh_open21", TypeName: "hundred", ClientGameType: 1002, RoomType: 51},
		{Number: 93015, NameZH: "hundred zjh open22", Symbol: "hundred_zjh_open22", TypeName: "hundred", ClientGameType: 1002, RoomType: 51},
		{Number: 93016, NameZH: "hundred zjh open31", Symbol: "hundred_zjh_open31", TypeName: "hundred", ClientGameType: 1002, RoomType: 51},
		{Number: 93017, NameZH: "hundred zjh hidden", Symbol: "hundred_zjh_hidden", TypeName: "hundred", ClientGameType: 1002, RoomType: 51},
		{Number: 93018, NameZH: "hundred niuniu look4", Symbol: "hundred_niuniu_look4", TypeName: "hundred", ClientGameType: 1002, RoomType: 52},
		{Number: 93019, NameZH: "hundred niuniu look2", Symbol: "hundred_niuniu_look2", TypeName: "hundred", ClientGameType: 1002, RoomType: 52},
		{Number: 93020, NameZH: "hundred niuniu look1", Symbol: "hundred_niuniu_look1", TypeName: "hundred", ClientGameType: 1002, RoomType: 52},
		{Number: 93021, NameZH: "hundred niuniu hidden", Symbol: "hundred_niuniu_hidden", TypeName: "hundred", ClientGameType: 1002, RoomType: 52},
		{Number: 93022, NameZH: "zha jin hua look2", Symbol: "ctjh_look2", TypeName: "normal", ClientGameType: 21, RoomType: 25},
		{Number: 93023, NameZH: "zha jin hua look1", Symbol: "ctjh_look1", TypeName: "normal", ClientGameType: 21, RoomType: 25},
		{Number: 93024, NameZH: "niuniu seven", Symbol: "qznn_seven", TypeName: "normal", ClientGameType: 24, RoomType: 24},
		{Number: 93025, NameZH: "niuniu hidden", Symbol: "qznn_hidden", TypeName: "normal", ClientGameType: 24, RoomType: 24},
		{Number: 93026, NameZH: "sss eight ghost", Symbol: "sss_eight_ghost", TypeName: "normal", ClientGameType: 27, RoomType: 27},
		{Number: 93027, NameZH: "blackjack casino", Symbol: "bj21_casino", TypeName: "normal", ClientGameType: 31, RoomType: 31},
		{Number: 93028, NameZH: "js mahjong four", Symbol: "jsmj_four", TypeName: "normal", ClientGameType: 26, RoomType: 26},
		{Number: 93029, NameZH: "cs mahjong four", Symbol: "csmj_four", TypeName: "normal", ClientGameType: 26, RoomType: 28},
		{Number: 93030, NameZH: "hz mahjong two", Symbol: "hzxl_two", TypeName: "normal", ClientGameType: 26, RoomType: 30},
		{Number: 93031, NameZH: "暴击德州不秀牌", Symbol: "dzpk_critical_no_show", TypeName: "normal", ClientGameType: 19, RoomType: 19},
		{Number: 93032, NameZH: "德州不秀牌", Symbol: "dzpk_no_show", TypeName: "normal", ClientGameType: 19, RoomType: 19},
		{Number: 93033, NameZH: "牛牛看四张", Symbol: "qznn_look4", TypeName: "normal", ClientGameType: 24, RoomType: 24},
		{Number: 91026, NameZH: "麻将", Symbol: "jsmj", TypeName: "normal", ClientGameType: 26, RoomType: 26},
		{Number: 91028, NameZH: "麻将", Symbol: "csmj", TypeName: "normal", ClientGameType: 26, RoomType: 28},
		{Number: 91030, NameZH: "麻将", Symbol: "hzxl", TypeName: "normal", ClientGameType: 26, RoomType: 30},
		{Number: 91027, NameZH: "十三水", Symbol: "sss", TypeName: "normal", ClientGameType: 27, RoomType: 27},
		{Number: 91031, NameZH: "常规二十一点", Symbol: "bj21", TypeName: "normal", ClientGameType: 31, RoomType: 31},
		{Number: 91032, NameZH: "三公暗一", Symbol: "sgya", TypeName: "normal", ClientGameType: 32, RoomType: 32},
		{Number: 92050, NameZH: "百人德州", Symbol: "hundred_holdem", TypeName: "hundred", ClientGameType: 1002, RoomType: 50},
		{Number: 92051, NameZH: "百人金花", Symbol: "hundred_zjh", TypeName: "hundred", ClientGameType: 1002, RoomType: 51},
		{Number: 92052, NameZH: "百人牛牛", Symbol: "hundred_niuniu", TypeName: "hundred", ClientGameType: 1002, RoomType: 52},
		{Number: 92053, NameZH: "奔驰宝马", Symbol: "arcade_bcbm", TypeName: "hundred", ClientGameType: 1002, RoomType: 53},
		{Number: 92054, NameZH: "森林舞会", Symbol: "arcade_slwh", TypeName: "hundred", ClientGameType: 1002, RoomType: 54},
		{Number: 92055, NameZH: "飞禽走兽", Symbol: "arcade_fqzs", TypeName: "hundred", ClientGameType: 1002, RoomType: 55},
		{Number: 92056, NameZH: "麻将转了", Symbol: "arcade_mjzl", TypeName: "hundred", ClientGameType: 1002, RoomType: 56},
		{Number: 92057, NameZH: "趣味捕鱼", Symbol: "arcade_qwby", TypeName: "hundred", ClientGameType: 1002, RoomType: 57},
		{Number: 92058, NameZH: "百人百家乐", Symbol: "brbjl", TypeName: "hundred", ClientGameType: 1002, RoomType: 58},
		{Number: 92059, NameZH: "百人龙虎斗", Symbol: "brlhd", TypeName: "hundred", ClientGameType: 1002, RoomType: 59},
		{Number: 92060, NameZH: "百人二十一点", Symbol: "hundred_blackjack", TypeName: "hundred", ClientGameType: 1002, RoomType: 60},
		{Number: 91061, NameZH: "麻将胡了", Symbol: "mjhl", TypeName: "slots", ClientGameType: 1004, RoomType: 61},
		{Number: 92062, NameZH: "百人麻将", Symbol: "hundred_mahjong", TypeName: "hundred", ClientGameType: 1002, RoomType: 62},
		{Number: 91063, NameZH: "赏金女王", Symbol: "sjnv", TypeName: "slots", ClientGameType: 1004, RoomType: 63},
	}
}
