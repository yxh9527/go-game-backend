package cmd

import (
	"gopkg.in/yaml.v2"
	"testing"
)

func TestDataCenterStorageTokenFromYAML(t *testing.T) {
	var rc dataCenterRunConfig
	input := []byte("server_port: 11036\nredis:\n  host: [localhost:6379]\ngogame_storage_token: fixture-token\n")
	if err := yaml.Unmarshal(input, &rc); err != nil {
		t.Fatal(err)
	}
	if rc.GogameStorageToken != "fixture-token" || rc.ServerPort != 11036 || len(rc.Redis.Host) != 1 {
		t.Fatal("storage token and base configuration were not decoded")
	}
}
