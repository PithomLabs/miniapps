package pricing

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
)

func sampleCard(t *testing.T) RateCard {
	t.Helper()
	raw, err := os.ReadFile("testdata/ratecard.sample.json")
	if err != nil {
		t.Fatalf("sample card: %v", err)
	}
	var card RateCard
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return card
}

// TestPriceSkillExamples pins the SKILL's three worked examples
// exactly (cents): the port is faithful iff these match.
func TestPriceSkillExamples(t *testing.T) {
	card := sampleCard(t)
	// Website form: 2500sf standard + pet + surface = $4,875.
	p, err := Price(PriceRequest{Address: "a", Type: TypeRescomm, Sqft: 2500,
		AddOns: []string{AddonPetTrauma, AddonSurfaceDefense}}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p.Total != 487500 {
		t.Fatalf("total = %d, want 487500", p.Total)
	}
	if len(p.Lines) != 3 || p.Lines[0].Total != 312500 {
		t.Fatalf("lines = %+v", p.Lines)
	}
	// Quick quote: 2-bed premium + cigarette = $1,650.
	p2, err := Price(PriceRequest{Address: "a", Type: TypeApartment, Bedrooms: 2,
		Premium: true, AddOns: []string{AddonCigaretteExt}}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Total != 165000 {
		t.Fatalf("total = %d, want 165000", p2.Total)
	}
	// One-shot: 2000sf + pet + surface = $3,900.
	p3, err := Price(PriceRequest{Address: "a", Type: TypeRescomm, Sqft: 2000,
		AddOns: []string{AddonPetTrauma, AddonSurfaceDefense}}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p3.Total != 390000 {
		t.Fatalf("total = %d, want 390000", p3.Total)
	}
}

func TestPriceTiersMinimums(t *testing.T) {
	card := sampleCard(t)
	// Tier edges: 1000 → tier1 rate 155; 1001 → tier2 rate 130.
	p1, err := Price(PriceRequest{Address: "a", Type: TypeRescomm, Sqft: 1000}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p1.Total != 1000*155 {
		t.Fatalf("1000sf = %d", p1.Total)
	}
	p2, err := Price(PriceRequest{Address: "a", Type: TypeRescomm, Sqft: 1001}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p2.Total != 1001*130 {
		t.Fatalf("1001sf = %d", p2.Total)
	}
	// Minimum bites: 500sf × 155 = 77500 < 120000 minimum.
	p3, err := Price(PriceRequest{Address: "a", Type: TypeRescomm, Sqft: 500}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p3.Total != 120000 {
		t.Fatalf("minimum total = %d, want 120000", p3.Total)
	}
	if !strings.Contains(p3.Lines[0].Notes, "minimum") {
		t.Fatalf("notes = %q", p3.Lines[0].Notes)
	}
	// Cigarette ext is a tier FLAT fee (pitfall 4): 2500sf tier3 → 55000.
	p4, err := Price(PriceRequest{Address: "a", Type: TypeRescomm, Sqft: 2500,
		AddOns: []string{AddonCigaretteExt}}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p4.Total != 312500+55000 {
		t.Fatalf("cig total = %d", p4.Total)
	}
	// Premium apartment surcharge (pitfall 3): 2-bed 100000 + 50000.
	p5, err := Price(PriceRequest{Address: "a", Type: TypeApartment, Bedrooms: 2, Premium: true}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p5.Total != 150000 {
		t.Fatalf("premium apt = %d", p5.Total)
	}
	// Range ±1500bps around 487500: [414375, 560625].
	p6, err := Price(PriceRequest{Address: "a", Type: TypeRescomm, Sqft: 2500,
		AddOns: []string{AddonPetTrauma, AddonSurfaceDefense}}, card)
	if err != nil {
		t.Fatal(err)
	}
	if p6.RangeLow != 414375 || p6.RangeHigh != 560625 {
		t.Fatalf("range = [%d, %d]", p6.RangeLow, p6.RangeHigh)
	}
	if p6.Subtotal != p6.Total || len(p6.Assumptions) == 0 {
		t.Fatalf("priced = %+v", p6)
	}
}

func TestValidate(t *testing.T) {
	good := PriceRequest{Address: "123 Main", Type: TypeRescomm, Sqft: 2000}
	if err := Validate(good); err != nil {
		t.Fatalf("good: %v", err)
	}
	cases := []struct {
		name string
		mut  func(*PriceRequest)
		want string
	}{
		{"no address", func(r *PriceRequest) { r.Address = "" }, "address"},
		{"bad type", func(r *PriceRequest) { r.Type = "mansion" }, "type"},
		{"zero sqft", func(r *PriceRequest) { r.Sqft = 0 }, "sqft"},
		{"sqft+bedrooms", func(r *PriceRequest) { r.Bedrooms = 2 }, "bedrooms"},
		{"bad bedrooms", func(r *PriceRequest) { r.Type = TypeApartment; r.Sqft = 0; r.Bedrooms = 5 }, "bedrooms"},
		{"apt+sqft", func(r *PriceRequest) { r.Type = TypeApartment; r.Bedrooms = 2 }, "sqft"},
		{"bad addon", func(r *PriceRequest) { r.AddOns = []string{"nitro"} }, "add_ons[0]"},
		{"dup addon", func(r *PriceRequest) { r.AddOns = []string{"pet_trauma", "pet_trauma"} }, "add_ons[1]"},
	}
	for _, tc := range cases {
		r := good
		r.AddOns = append([]string(nil), good.AddOns...)
		tc.mut(&r)
		var verr *ValidationError
		if err := Validate(r); !errors.As(err, &verr) {
			t.Fatalf("%s: = %v, want ValidationError", tc.name, err)
		} else if verr.Field != tc.want {
			t.Fatalf("%s: field = %q, want %q", tc.name, verr.Field, tc.want)
		}
	}
}
