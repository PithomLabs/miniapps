package ops

import (
	"testing"

	miniapp "github.com/PithomLabs/miniapp-studio/sdk"
)

func TestEstimateKey(t *testing.T) {
	if got := EstimateKey(CreateEstimate{EstimateID: "e-9"}); got != "estimate:e-9" {
		t.Fatalf("key = %q", got)
	}
	if got := GetKey(GetEstimate{EstimateID: "e-9"}); got != "estimate:e-9" {
		t.Fatalf("get key = %q", got)
	}
}

func TestValidateCreate(t *testing.T) {
	ok := CreateEstimate{EstimateID: "e-1", Customer: "C", AmountCents: 100}
	if err := ValidateCreate(ok); err != nil {
		t.Fatalf("valid rejected: %v", err)
	}
	for _, bad := range []CreateEstimate{
		{},
		{EstimateID: "e-1", AmountCents: 100},
		{EstimateID: "e-1", Customer: "C"},
		{EstimateID: "e-1", Customer: "C", AmountCents: -5},
	} {
		if err := ValidateCreate(bad); err == nil {
			t.Fatalf("invalid accepted: %+v", bad)
		}
	}
}

func TestNewDraft(t *testing.T) {
	d := NewDraft(CreateEstimate{EstimateID: "e-1", Customer: "C", AmountCents: 250})
	if d.ID != "e-1" || d.Customer != "C" || d.AmountCents != 250 || d.Status != "draft" {
		t.Fatalf("draft = %+v", d)
	}
}

func TestFindEstimate(t *testing.T) {
	e, err := FindEstimate(demoStore, "e-001")
	if err != nil || e.Customer != "Rivera household" {
		t.Fatalf("hit = %+v %v", e, err)
	}
	if _, err := FindEstimate(demoStore, "missing"); err != errEstimateNotFound {
		t.Fatalf("miss err = %v", err)
	}
}

func TestMatchLeads(t *testing.T) {
	if got := MatchLeads(demoLeads, ""); len(got) != 3 {
		t.Fatalf("empty query = %d, want 3", len(got))
	}
	got := MatchLeads(demoLeads, "REWIRE")
	if len(got) != 1 || got[0].ID != "l-2" {
		t.Fatalf("rewire = %+v", got)
	}
	if got := MatchLeads(demoLeads, "pool"); len(got) != 0 {
		t.Fatalf("pool = %+v", got)
	}
}

func TestRegistrations(t *testing.T) {
	ops := App.Operations()
	if len(ops) != 4 {
		t.Fatalf("ops = %d, want 4", len(ops))
	}
	byName := map[string]miniapp.Registration{}
	for _, o := range ops {
		byName[o.Name] = o
	}
	cmd, ok := byName["estimate.create"]
	if !ok || cmd.Kind != miniapp.OpCommand || cmd.Permission != "estimate.create" || !cmd.Keyed {
		t.Fatalf("command = %+v", cmd)
	}
	get, ok := byName["estimate.get"]
	if !ok || get.Kind != miniapp.OpQuery || get.Permission != "estimate.read" || !get.Keyed || get.Unkeyed {
		t.Fatalf("get = %+v", get)
	}
	search, ok := byName["lead.search"]
	if !ok || search.Kind != miniapp.OpQuery || !search.Unkeyed || search.Keyed {
		t.Fatalf("search = %+v", search)
	}
	job, ok := byName["estimate.followup"]
	if !ok || job.Kind != miniapp.OpJob || job.Permission != "estimate.followup" || !job.Keyed {
		t.Fatalf("job = %+v", job)
	}
	if len(job.Uses) != 1 || job.Uses[0].ID != "mom.mailer" {
		t.Fatalf("job uses = %+v", job.Uses)
	}
	if job.Version != 1 {
		t.Fatalf("job version = %d, want 1", job.Version)
	}
	for _, o := range ops {
		if o.Kind == miniapp.OpJob {
			continue
		}
		if len(o.Uses) != 0 {
			t.Fatalf("Class A op %s declares capabilities: %v", o.Name, o.Uses)
		}
		if o.Version != 0 {
			t.Fatalf("Class A op %s carries version %d", o.Name, o.Version)
		}
	}
}
