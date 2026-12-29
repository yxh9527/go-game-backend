package v2

import "github.com/olivere/elastic/v7"

// Use stored strings for both new numbers and historical documents.
// A read must never consume a sequence value or guess a timestamp.
func publicSettlementQuery(number string) *elastic.BoolQuery {
	return elastic.NewBoolQuery().Should(
		elastic.NewTermQuery("roundID.keyword", number),
		elastic.NewTermQuery("roundID", number),
		elastic.NewMatchPhraseQuery("roundID", number),
	).MinimumNumberShouldMatch(1)
}

func settlementRoundQuery(number string) elastic.Query {
	return publicSettlementQuery(number).Should(
		elastic.NewTermQuery("financialRoundID", number),
		elastic.NewTermQuery("financialRoundID.keyword", number),
	)
}
