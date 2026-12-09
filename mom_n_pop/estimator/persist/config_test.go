package persist

import (
	"os"
	"strings"
	"testing"

	pricing "github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

func sampleCard(t *testing.T) pricing.RateCard {
	t.Helper()
	card, err := LoadRateCard("testdata/ratecard.sample.json")
	if err != nil {
		t.Fatalf("sample card: %v", err)
	}
	return card
}

func TestLoadRateCard(t *testing.T) {
	card := sampleCard(t)
	if len(card.Rescomm.Standard.Tiers) != 6 || card.ValidDays != 30 || card.RangeBps != 1500 {
		t.Fatalf("card = %+v", card)
	}
	write := func(body string) string {
		t.Helper()
		p := t.TempDir() + "/c.json"
		if err := os.WriteFile(p, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	base := `{"regions":{"standard":{"label":"S","counties":["C"]},"premium":{"label":"P","counties":["C"]}},` +
		`"rescomm":{"standard":{"tiers":[{"max_sqft":999999,"rate_cents":100}],"addons":{}},"premium":{"tiers":[{"max_sqft":999999,"rate_cents":100}],"addons":{}}},` +
		`"apartments":{"standard":{"rates":{"1_bed":1,"2_bed":1,"3_bed":1},"addons":{}},"premium":{"rates":{"1_bed":1,"2_bed":1,"3_bed":1},"addons":{}}},` +
		`"estimate_number_prefix":"EST","estimate_valid_days":30,"range_bps":1500}`
	if _, err := LoadRateCard(write(base)); err != nil {
		t.Fatalf("minimal valid: %v", err)
	}
	bads := []string{
		strings.Replace(base, `"tiers":[{"max_sqft":999999`, `"tiers":[{"max_sqft":500},{"max_sqft":400`, 1), // descending
		strings.Replace(base, `"1_bed":1,`, ``, 1),                                                           // missing bedroom key
		strings.Replace(base, `"EST"`, `"est"`, 1),                                                           // lowercase prefix
		strings.Replace(base, `"range_bps":1500`, `"range_bps":9999`, 1),                                     // range cap
		strings.Replace(base, `"rate_cents":100`, `"rate_cents":-1`, 1),                                      // negative rate
	}
	for i, b := range bads {
		if _, err := LoadRateCard(write(b)); err == nil {
			t.Fatalf("bad config %d accepted", i)
		}
	}
}

func TestParseRequestStrict(t *testing.T) {
	if _, err := ParseRequest([]byte(`{"address":"a","type":"apartment","bedrooms":2,"typo":1}`)); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := ParseRequest(nil); err == nil {
		t.Fatal("empty accepted")
	}
}
