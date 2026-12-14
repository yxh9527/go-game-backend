package gogame

// MatchPublication retains the original target/result set for a platform publication.
type MatchPublication struct {
	RequestId  string `gorm:"column:request_id;size:80;primaryKey;" json:"request_id"`
	ConfigHash string `gorm:"column:config_hash;size:64;not null;" json:"config_hash"`
	MatchIds   string `gorm:"column:match_ids;type:longtext;not null;" json:"match_ids"`
	CreatedAt  int64  `gorm:"column:created_at;not null;" json:"created_at"`
}

func (*MatchPublication) TableName() string { return "gg_match_publication" }
