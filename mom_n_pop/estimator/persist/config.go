package persist

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	pricing "github.com/PithomLabs/miniapps/mom_n_pop/estimator/pricing"
)

// Config caps (engineering bounds).
const (
	MaxTiers      = 64
	MaxUnitCents  = 1_000_000_000_00
	MaxMoneyCents = 9_000_000_000_00
)

// LoadRateCard reads and validates the operator rate card. Unknown
// JSON fields are tolerated (`_comment`); every pricing value is
// validated (tiers ascending, rates bounded, bedroom keys exact).
func LoadRateCard(path string) (pricing.RateCard, error) {
	var zero pricing.RateCard
	raw, err := os.ReadFile(path)
	if err != nil {
		return zero, fmt.Errorf("rate card %s: %w", path, err)
	}
	var card pricing.RateCard
	if err := json.Unmarshal(raw, &card); err != nil {
		return zero, fmt.Errorf("rate card %s: %w", path, err)
	}
	if err := validateCard(path, &card); err != nil {
		return zero, err
	}
	return card, nil
}

func validateCard(path string, c *pricing.RateCard) error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("rate card %s: "+format, append([]any{path}, args...)...)
	}
	for _, rg := range []struct {
		name string
		def  pricing.RegionDef
	}{{"standard", c.Regions.Standard}, {"premium", c.Regions.Premium}} {
		if strings.TrimSpace(rg.def.Label) == "" {
			return bad("regions.%s.label required", rg.name)
		}
		if len(rg.def.Counties) == 0 {
			return bad("regions.%s.counties needs at least one entry", rg.name)
		}
	}
	for _, rr := range []struct {
		name string
		reg  pricing.RescommRegion
	}{{"standard", c.Rescomm.Standard}, {"premium", c.Rescomm.Premium}} {
		if len(rr.reg.Tiers) == 0 || len(rr.reg.Tiers) > MaxTiers {
			return bad("rescomm.%s.tiers must hold 1-%d bands", rr.name, MaxTiers)
		}
		var prev int64
		for i, t := range rr.reg.Tiers {
			p := fmt.Sprintf("rescomm.%s.tiers[%d]", rr.name, i)
			if t.MaxSqft <= prev {
				return bad("%s.max_sqft must ascend", p)
			}
			prev = t.MaxSqft
			for _, f := range []struct {
				n string
				v int64
			}{{"rate_cents", t.RateCents}, {"minimum_cents", t.MinimumCents}, {"cigarette_ext_cents", t.CigaretteExtCents}} {
				if f.v < 0 || f.v > MaxMoneyCents {
					return bad("%s.%s out of range", p, f.n)
				}
			}
		}
		a := rr.reg.Addons
		for _, f := range []struct {
			n string
			v int64
		}{{"pet_trauma_per_sqft_cents", a.PetTraumaPerSqftCents}, {"surface_defense_per_sqft_cents", a.SurfaceDefensePerSqftCents}, {"high_rise_flat_cents", a.HighRiseFlatCents}} {
			if f.v < 0 || f.v > MaxMoneyCents {
				return bad("rescomm.%s.addons.%s out of range", rr.name, f.n)
			}
		}
	}
	for _, ar := range []struct {
		name string
		reg  pricing.AptRegion
	}{{"standard", c.Apartments.Standard}, {"premium", c.Apartments.Premium}} {
		for _, k := range []string{"1_bed", "2_bed", "3_bed"} {
			v, ok := ar.reg.Rates[k]
			if !ok {
				return bad("apartments.%s.rates missing %q", ar.name, k)
			}
			if v < 0 || v > MaxMoneyCents {
				return bad("apartments.%s.rates.%s out of range", ar.name, k)
			}
		}
		if ar.reg.SurchargeFlatCents < 0 || ar.reg.SurchargeFlatCents > MaxMoneyCents {
			return bad("apartments.%s.surcharge_flat_cents out of range", ar.name)
		}
		a := ar.reg.Addons
		for _, f := range []struct {
			n string
			v int64
		}{{"pet_trauma_flat_cents", a.PetTraumaFlatCents}, {"surface_defense_flat_cents", a.SurfaceDefenseFlatCents}, {"cigarette_ext_flat_cents", a.CigaretteExtFlatCents}} {
			if f.v < 0 || f.v > MaxMoneyCents {
				return bad("apartments.%s.addons.%s out of range", ar.name, f.n)
			}
		}
	}
	if len(c.NumberPrefix) == 0 || len(c.NumberPrefix) > 8 {
		return bad("estimate_number_prefix must be 1-8 chars")
	}
	for _, r := range c.NumberPrefix {
		if r < 'A' || r > 'Z' {
			return bad("estimate_number_prefix must be uppercase letters")
		}
	}
	if c.ValidDays < 1 || c.ValidDays > 365 {
		return bad("estimate_valid_days must be 1-365")
	}
	if c.RangeBps < 0 || c.RangeBps > 5000 {
		return bad("range_bps must be 0-5000")
	}
	return nil
}

// ParseRequest strict-decodes one pricing request: unknown fields
// are rejected so a typo'd key never silently drops data.
func ParseRequest(raw []byte) (pricing.PriceRequest, error) {
	var zero pricing.PriceRequest
	if len(raw) == 0 || len(raw) > 1<<20 {
		return zero, fmt.Errorf("request must be 1-1048576 bytes")
	}
	var r pricing.PriceRequest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return zero, fmt.Errorf("request JSON: %w", err)
	}
	return r, nil
}
