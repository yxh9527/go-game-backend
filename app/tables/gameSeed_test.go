package tables

import (
	"testing"

	"app/tables/gogame"
	"app/tables/manager"
)

func TestGameServerSeedsProjectToDistinctFinancialGames(t *testing.T) {
	seeds := GameServerSeeds()
	if len(seeds) != 57 {
		t.Fatalf("got %d game-server room seeds, want 57", len(seeds))
	}

	games := make([]*manager.Game, 0, len(seeds))
	for _, seed := range seeds {
		clientGameType, roomType := seed.ClientGameType, seed.RoomType
		games = append(games, &manager.Game{
			Number: seed.Number, ConfName: seed.Symbol, State: 1, IsFrozen: 0,
			ClientGameType: &clientGameType, RoomType: &roomType,
		})
	}

	routes, err := gogame.ProjectGameRoutes(games)
	if err != nil {
		t.Fatalf("server seeds do not form a valid financial game catalogue: %v", err)
	}
	if len(routes) != len(seeds) {
		t.Fatalf("projected %d routes from %d seeds", len(routes), len(seeds))
	}
}

func TestZjhPlayModesHaveDistinctNumbers(t *testing.T) {
	byMode := make(map[uint32]int)
	for _, seed := range GameServerSeeds() {
		if seed.ClientGameType == 21 && seed.RoomType == 25 {
			byMode[uint32(seed.Number)]++
		}
	}
	if len(byMode) != 3 {
		t.Fatalf("got %d ZJH financial game numbers, want standard/look-one/look-two", len(byMode))
	}
}
