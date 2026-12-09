// Package main implements estimator-pro (M2): deterministic tiered
// service-job pricing ported from Mom-n-Pop skills/estimator-engine.
// Zero external dependencies (pure compute + Miniapp-owned Postgres),
// zero Studio imports. Money is int64 cents throughout.
package pricing

import (
	"fmt"
	"strings"
)

// Add-on vocabulary (exact SKILL codes — Miniapp-fixed, not operator
// config; unknown codes are errors, never invented pricing).
const (
	AddonPetTrauma      = "pet_trauma"
	AddonSurfaceDefense = "surface_defense"
	AddonCigaretteExt   = "cigarette_ext"
	AddonHighRise       = "high_rise"
)

// Property types.
const (
	TypeRescomm   = "residential_commercial"
	TypeApartment = "apartment"
)

// Limits (engineering bounds).
const (
	MaxAddressLen = 512
	MaxSqft       = 999999
	MaxAddons     = 8
)

// PriceRequest is one pricing job.
type PriceRequest struct {
	Address  string   `json:"address"`
	Type     string   `json:"type"`
	Sqft     int64    `json:"sqft"`
	Bedrooms int      `json:"bedrooms"`
	Premium  bool     `json:"is_premium_region"`
	AddOns   []string `json:"add_ons"`
}

// ValidationError names the offending field path.
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	return fmt.Sprintf("invalid %s: %s", e.Field, e.Message)
}

// Validate checks shape only (catalog/codes checked at pricing).
func Validate(r PriceRequest) error {
	if strings.TrimSpace(r.Address) == "" {
		return &ValidationError{Field: "address", Message: "required"}
	}
	if len(r.Address) > MaxAddressLen {
		return &ValidationError{Field: "address", Message: "too long"}
	}
	switch r.Type {
	case TypeRescomm:
		if r.Sqft <= 0 {
			return &ValidationError{Field: "sqft", Message: "positive square footage required"}
		}
		if r.Sqft > MaxSqft {
			return &ValidationError{Field: "sqft", Message: "exceeds maximum"}
		}
		if r.Bedrooms != 0 {
			return &ValidationError{Field: "bedrooms", Message: "must be zero for residential/commercial (SKILL pitfall 2)"}
		}
	case TypeApartment:
		if r.Bedrooms < 1 || r.Bedrooms > 3 {
			return &ValidationError{Field: "bedrooms", Message: "must be 1, 2, or 3"}
		}
		if r.Sqft != 0 {
			return &ValidationError{Field: "sqft", Message: "must be zero for apartments (flat bedroom rates, SKILL pitfall 2)"}
		}
	default:
		return &ValidationError{Field: "type", Message: "must be residential_commercial or apartment"}
	}
	if len(r.AddOns) > MaxAddons {
		return &ValidationError{Field: "add_ons", Message: "too many"}
	}
	seen := map[string]bool{}
	for i, a := range r.AddOns {
		switch a {
		case AddonPetTrauma, AddonSurfaceDefense, AddonCigaretteExt, AddonHighRise:
		default:
			return &ValidationError{Field: fmt.Sprintf("add_ons[%d]", i), Message: fmt.Sprintf("unknown code %q", a)}
		}
		if seen[a] {
			return &ValidationError{Field: fmt.Sprintf("add_ons[%d]", i), Message: fmt.Sprintf("duplicate code %q", a)}
		}
		seen[a] = true
	}
	return nil
}

// Tier is one sqft band (operator config, cents).
type Tier struct {
	MaxSqft           int64 `json:"max_sqft"`
	RateCents         int64 `json:"rate_cents"`
	MinimumCents      int64 `json:"minimum_cents"`
	CigaretteExtCents int64 `json:"cigarette_ext_cents"`
}

// RescommAddons are per-sqft (pet/surface) + flat (high-rise) addons.
type RescommAddons struct {
	PetTraumaPerSqftCents      int64 `json:"pet_trauma_per_sqft_cents"`
	SurfaceDefensePerSqftCents int64 `json:"surface_defense_per_sqft_cents"`
	HighRiseFlatCents          int64 `json:"high_rise_flat_cents"`
}

// RescommRegion is one region's tier table + addons.
type RescommRegion struct {
	Tiers  []Tier        `json:"tiers"`
	Addons RescommAddons `json:"addons"`
}

// AptAddons are flat addons (SKILL: per-sf for Res/Comm, flat for
// apartments — pitfall 7. cigarette_ext_flat is explicit config per
// NOTE A6: the SKILL's apartment examples imply $150).
type AptAddons struct {
	PetTraumaFlatCents      int64 `json:"pet_trauma_flat_cents"`
	SurfaceDefenseFlatCents int64 `json:"surface_defense_flat_cents"`
	CigaretteExtFlatCents   int64 `json:"cigarette_ext_flat_cents"`
}

// AptRegion is one region's bedroom rates + surcharge + addons.
type AptRegion struct {
	Rates              map[string]int64 `json:"rates"`
	SurchargeFlatCents int64            `json:"surcharge_flat_cents"`
	Addons             AptAddons        `json:"addons"`
}

// RateCard is the operator's complete pricing policy.
type RateCard struct {
	Regions struct {
		Standard RegionDef `json:"standard"`
		Premium  RegionDef `json:"premium"`
	} `json:"regions"`
	Rescomm struct {
		Standard RescommRegion `json:"standard"`
		Premium  RescommRegion `json:"premium"`
	} `json:"rescomm"`
	Apartments struct {
		Standard AptRegion `json:"standard"`
		Premium  AptRegion `json:"premium"`
	} `json:"apartments"`
	NumberPrefix string `json:"estimate_number_prefix"`
	ValidDays    int    `json:"estimate_valid_days"`
	RangeBps     int64  `json:"range_bps"`
}

// RegionDef labels a region (address→region mapping is operator
// process; the Miniapp takes is_premium_region as explicit input).
type RegionDef struct {
	Label    string   `json:"label"`
	Counties []string `json:"counties"`
}

// LineItem is one priced line (SKILL output schema, cents).
type LineItem struct {
	Description string `json:"description"`
	Quantity    int64  `json:"quantity"`
	Unit        string `json:"unit"`
	UnitPrice   int64  `json:"unit_price_cents"`
	Total       int64  `json:"total_cents"`
	Notes       string `json:"notes"`
}

// Priced is the computed estimate (pre-numbering).
type Priced struct {
	Lines       []LineItem `json:"lines"`
	Subtotal    int64      `json:"subtotal_cents"`
	Total       int64      `json:"total_cents"`
	RangeLow    int64      `json:"range_low_cents"`
	RangeHigh   int64      `json:"range_high_cents"`
	Confidence  string     `json:"confidence"`
	Assumptions []string   `json:"assumptions"`
}

// Price applies SKILL calculation rules 1–6. Pure function of
// (request, card). All totals overflow-checked.
func Price(r PriceRequest, card RateCard) (Priced, error) {
	var zero Priced
	if err := Validate(r); err != nil {
		return zero, err
	}
	region := "standard"
	if r.Premium {
		region = "premium"
	}
	var out Priced
	var err error
	if r.Type == TypeRescomm {
		out, err = priceRescomm(r, region, card)
	} else {
		out, err = priceApartment(r, region, card)
	}
	if err != nil {
		return zero, err
	}
	out.Subtotal = out.Total
	out.RangeLow = out.Total * (10000 - card.RangeBps) / 10000
	out.RangeHigh = out.Total * (10000 + card.RangeBps) / 10000
	if len(r.AddOns) == 0 && !r.Premium {
		out.Confidence = "high"
	} else {
		out.Confidence = "medium" // NOTE A2: Miniapp policy, not source truth
	}
	return out, nil
}

func priceRescomm(r PriceRequest, region string, card RateCard) (Priced, error) {
	var zero Priced
	rr := card.Rescomm.Standard
	if region == "premium" {
		rr = card.Rescomm.Premium
	}
	tier, prevMax, ok := findTier(rr.Tiers, r.Sqft)
	if !ok {
		return zero, fmt.Errorf("square footage %d beyond largest configured tier (operator extends rate card)", r.Sqft)
	}
	var out Priced
	base := tier.RateCents * r.Sqft
	if tier.RateCents != 0 && base/tier.RateCents != r.Sqft {
		return zero, fmt.Errorf("base total overflows int64")
	}
	notes := ""
	if tier.MinimumCents > 0 && base < tier.MinimumCents {
		base = tier.MinimumCents
		notes = "minimum applied"
	}
	out.Lines = append(out.Lines, LineItem{
		Description: fmt.Sprintf("Base treatment %s (%d-%d sf @ tier rate)", region, prevMax+1, tier.MaxSqft),
		Quantity:    r.Sqft, Unit: "sf", UnitPrice: tier.RateCents, Total: base, Notes: notes,
	})
	out.Total = base
	out.Assumptions = append(out.Assumptions,
		fmt.Sprintf("region: %s", region),
		fmt.Sprintf("tier: %d-%d sf", prevMax+1, tier.MaxSqft))
	for _, a := range r.AddOns {
		var li LineItem
		switch a {
		case AddonPetTrauma:
			li = LineItem{Description: "Pet/Trauma add-on", Quantity: r.Sqft, Unit: "sf",
				UnitPrice: rr.Addons.PetTraumaPerSqftCents, Total: rr.Addons.PetTraumaPerSqftCents * r.Sqft}
		case AddonSurfaceDefense:
			li = LineItem{Description: "Surface Defense add-on", Quantity: r.Sqft, Unit: "sf",
				UnitPrice: rr.Addons.SurfaceDefensePerSqftCents, Total: rr.Addons.SurfaceDefensePerSqftCents * r.Sqft}
		case AddonCigaretteExt:
			// SKILL pitfall 4: tier-based FLAT fee, never per-sf.
			li = LineItem{Description: "Cigarette extended (>5yrs) add-on", Quantity: 1, Unit: "job",
				UnitPrice: tier.CigaretteExtCents, Total: tier.CigaretteExtCents}
		case AddonHighRise:
			li = LineItem{Description: "High Rise Condo", Quantity: 1, Unit: "job",
				UnitPrice: rr.Addons.HighRiseFlatCents, Total: rr.Addons.HighRiseFlatCents}
		}
		if out.Total+li.Total < out.Total {
			return zero, fmt.Errorf("grand total overflows int64")
		}
		out.Total += li.Total
		out.Lines = append(out.Lines, li)
	}
	return out, nil
}

func priceApartment(r PriceRequest, region string, card RateCard) (Priced, error) {
	var zero Priced
	ar := card.Apartments.Standard
	if region == "premium" {
		ar = card.Apartments.Premium
	}
	key := fmt.Sprintf("%d_bed", r.Bedrooms)
	base, ok := ar.Rates[key]
	if !ok {
		return zero, fmt.Errorf("no %s rate for %d bedrooms (operator rate card)", region, r.Bedrooms)
	}
	var out Priced
	out.Lines = append(out.Lines, LineItem{
		Description: fmt.Sprintf("Apartment base %d-bed (%s)", r.Bedrooms, region),
		Quantity:    1, Unit: "each", UnitPrice: base, Total: base,
	})
	out.Total = base
	if region == "premium" && ar.SurchargeFlatCents > 0 {
		out.Lines = append(out.Lines, LineItem{
			Description: "Premium region surcharge", Quantity: 1, Unit: "job",
			UnitPrice: ar.SurchargeFlatCents, Total: ar.SurchargeFlatCents,
		})
		out.Total += ar.SurchargeFlatCents
	}
	out.Assumptions = append(out.Assumptions, fmt.Sprintf("region: %s", region),
		fmt.Sprintf("bedroom rate: %s", key))
	for _, a := range r.AddOns {
		var li LineItem
		switch a {
		case AddonPetTrauma:
			li = LineItem{Description: "Pet/Trauma add-on", Quantity: 1, Unit: "each",
				UnitPrice: ar.Addons.PetTraumaFlatCents, Total: ar.Addons.PetTraumaFlatCents}
		case AddonSurfaceDefense:
			li = LineItem{Description: "Surface Defense add-on", Quantity: 1, Unit: "each",
				UnitPrice: ar.Addons.SurfaceDefenseFlatCents, Total: ar.Addons.SurfaceDefenseFlatCents}
		case AddonCigaretteExt:
			li = LineItem{Description: "Cigarette extended add-on", Quantity: 1, Unit: "each",
				UnitPrice: ar.Addons.CigaretteExtFlatCents, Total: ar.Addons.CigaretteExtFlatCents}
		case AddonHighRise:
			// Apartments have no high-rise table; reuse the
			// rescomm flat for the region (documented choice —
			// SKILL pitfall 6 says per-job both regions).
			flat := card.Rescomm.Standard.Addons.HighRiseFlatCents
			if region == "premium" {
				flat = card.Rescomm.Premium.Addons.HighRiseFlatCents
			}
			li = LineItem{Description: "High Rise Condo", Quantity: 1, Unit: "job",
				UnitPrice: flat, Total: flat}
		}
		if out.Total+li.Total < out.Total {
			return zero, fmt.Errorf("grand total overflows int64")
		}
		out.Total += li.Total
		out.Lines = append(out.Lines, li)
	}
	return out, nil
}

// findTier returns the first tier with sqft <= max (tiers ascending)
// plus the previous tier's max for band labeling.
func findTier(tiers []Tier, sqft int64) (Tier, int64, bool) {
	var prev int64
	for _, t := range tiers {
		if sqft <= t.MaxSqft {
			return t, prev, true
		}
		prev = t.MaxSqft
	}
	return Tier{}, 0, false
}
