package adapters

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PithomLabs/miniapps/distance/db"
	"github.com/PithomLabs/miniapps/distance/db/store"
	"github.com/PithomLabs/miniapps/distance/fakes/calendar"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	poolOnce sync.Once
	pool     *pgxpool.Pool
	poolErr  error
	idSeq    atomic.Int64
)

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	poolOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if _, err := db.Migrate(ctx, dsn); err != nil {
			poolErr = err
			return
		}
		pool, poolErr = pgxpool.New(ctx, dsn)
	})
	if poolErr != nil {
		t.Fatalf("pool: %v", poolErr)
	}
	return pool
}

func ctxTest() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

// calSeam adapts the P2 calendar fake to the Core-owned Calendar
// seam. The shim lives in test code only: production Core depends
// on the Calendar interface, never on distance/fakes (role-guard
// enforced). The adapter tests still exercise the canonical P2
// fake semantics through the seam, so the seam is proven against
// the same double the rest of the suite uses.
type calSeam struct{ f *calendar.Fake }

var _ Calendar = calSeam{}

func (c calSeam) Hold(resource string, start time.Time, contactRef, key string) (CalSlot, error) {
	s, err := c.f.Hold(resource, start, contactRef, key)
	return CalSlot{Resource: s.Resource, Start: s.Start, State: s.State}, err
}

func (c calSeam) Confirm(resource string, start time.Time, contactRef, key string) (CalSlot, error) {
	s, err := c.f.Confirm(resource, start, contactRef, key)
	return CalSlot{Resource: s.Resource, Start: s.Start, State: s.State}, err
}

func (c calSeam) Cancel(resource string, start time.Time, key string) error {
	return c.f.Cancel(resource, start, key)
}

// TestCalendarSeamVocabulary pins the seam vocabulary to the P2
// fake's: if either side renames "confirmed", the seam must be
// updated deliberately, never drift into double-booking.
func TestCalendarSeamVocabulary(t *testing.T) {
	if StateConfirmed != calendar.StateConfirmed {
		t.Fatalf("seam drift: adapters=%q fake=%q", StateConfirmed, calendar.StateConfirmed)
	}
}

func mk(t *testing.T, prefix string) string {
	t.Helper()
	n := idSeq.Add(1)
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, t.Name())
	return fmt.Sprintf("%s_%s_%d", prefix, name, n)
}

func fixtureConv(t *testing.T, s *store.Store) (tenant, conv string) {
	t.Helper()
	ctx, cancel := ctxTest()
	defer cancel()
	tenant = mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tenant, "t"); err != nil {
		t.Fatal(err)
	}
	pr := mk(t, "pr")
	if _, err := s.CreateProject(ctx, tenant, pr, "p"); err != nil {
		t.Fatal(err)
	}
	ct := mk(t, "ct")
	if _, err := s.CreateContact(ctx, tenant, ct, "c"); err != nil {
		t.Fatal(err)
	}
	conv = mk(t, "cv")
	if _, err := s.CreateConversation(ctx, tenant, conv, pr, ct); err != nil {
		t.Fatal(err)
	}
	return tenant, conv
}

// TestBookingConfirmCrashConverges is the crash-shape twin of the
// HoldConfirm replay: the provider confirmed under our key but the
// booking row was never updated (crash between provider-confirm and
// row write). Re-execution must converge via the Hold-first state
// check — never blind re-Confirm (which the contract refuses).
func TestBookingConfirmCrashConverges(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	key := mk(t, "key")
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", key, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	// The lost attempt: hold + confirm reached the provider, then the
	// worker died before touching the booking row.
	if _, err := cal.Hold(bk.Resource, slot, bk.ConversationID, key); err != nil {
		t.Fatal(err)
	}
	if _, err := cal.Confirm(bk.Resource, slot, bk.ConversationID, key); err != nil {
		t.Fatal(err)
	}
	ex := &BookingExecutor{Store: s, Cal: calSeam{cal}}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectDone {
		t.Fatalf("crash replay: %+v (must converge, never mismatch-fail)", out)
	}
	got, err := s.GetBooking(ctx, tn, bk.ID)
	if err != nil || got.Status != store.BookingConfirmed || got.ProviderRef == "" {
		t.Fatalf("booking: %+v %v", got, err)
	}
}

func TestBookingHoldConfirm(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(48 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	ex := &BookingExecutor{Store: s, Cal: calSeam{cal}}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectDone {
		t.Fatalf("outcome: %+v", out)
	}
	got, err := s.GetBooking(ctx, tn, bk.ID)
	if err != nil || got.Status != store.BookingConfirmed || got.ProviderRef == "" {
		t.Fatalf("booking: %+v %v", got, err)
	}
	// Idempotent re-execution converges (same key replays the hold).
	out2, err := ex.Execute(ctx, tn, ef)
	if err != nil || out2.Status != store.EffectDone || out2.OutcomeRef != out.OutcomeRef {
		t.Fatalf("replay: %+v %v", out2, err)
	}
}

func TestBookingDoubleHoldRefused(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(72 * time.Hour)
	res := "room-" + mk(t, "r")
	mkBooked := func(t *testing.T) string {
		bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, res,
			slot, slot.Add(time.Hour), time.Time{})
		if err != nil {
			t.Fatal(err)
		}
		return bk.ID
	}
	bk1, bk2 := mkBooked(t), mkBooked(t)
	cal := &calendar.Fake{}
	cal.Seed(res, []time.Time{slot}, time.Hour)
	ex := &BookingExecutor{Store: s, Cal: calSeam{cal}}
	mkEff := func(t *testing.T, bk string) *store.Effect {
		ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk); err != nil {
			t.Fatal(err)
		}
		ef, err = s.GetEffect(ctx, tn, ef.ID)
		if err != nil {
			t.Fatal(err)
		}
		return ef
	}
	if out, err := ex.Execute(ctx, tn, mkEff(t, bk1)); err != nil || out.Status != store.EffectDone {
		t.Fatalf("first: %+v %v", out, err)
	}
	// Same slot, different booking + key: provider refuses.
	out, err := ex.Execute(ctx, tn, mkEff(t, bk2))
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectFailed {
		t.Fatalf("double-hold: %+v (must refuse, never double-book)", out)
	}
	got, _ := s.GetBooking(ctx, tn, bk2)
	if got.Status == store.BookingConfirmed {
		t.Fatalf("double booking confirmed: %+v", got)
	}
}

func TestBookingExpiryReleases(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	tn, cv := fixtureConv(t, s)
	slot := time.Now().UTC().Truncate(time.Second).Add(96 * time.Hour)
	bk, err := s.CreateBooking(ctx, tn, mk(t, "bk"), cv, "room-"+mk(t, "r"),
		slot, slot.Add(time.Hour), time.Now().UTC().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	ef, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "book", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachEffectSubject(ctx, tn, ef.ID, "booking", bk.ID); err != nil {
		t.Fatal(err)
	}
	ef, err = s.GetEffect(ctx, tn, ef.ID)
	if err != nil {
		t.Fatal(err)
	}
	cal := &calendar.Fake{}
	cal.Seed(bk.Resource, []time.Time{slot}, time.Hour)
	ex := &BookingExecutor{Store: s, Cal: calSeam{cal}}
	out, err := ex.Execute(ctx, tn, ef)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != store.EffectFailed {
		t.Fatalf("expired: %+v", out)
	}
	got, _ := s.GetBooking(ctx, tn, bk.ID)
	if got.Status != store.BookingExpired {
		t.Fatalf("booking: %+v", got)
	}
	// Unknown kinds and missing subjects fail explicitly, never silently.
	ef2, err := s.CreateEffect(ctx, tn, mk(t, "ef"), cv, "teleport", mk(t, "key"), 0)
	if err != nil {
		t.Fatal(err)
	}
	ef2, _ = s.GetEffect(ctx, tn, ef2.ID)
	out, err = ex.Execute(ctx, tn, ef2)
	if err != nil || out.Status != store.EffectFailed {
		t.Fatalf("unknown kind: %+v %v", out, err)
	}
}

func TestWebhookDeliveryBattery(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	key := []byte("test-hmac-key-32-bytes-long!!!!")
	fe := NewFakeEndpoint(t, key)
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: key, Roots: fe.Roots, Timeout: 5 * time.Second}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	mkNotif := func(t *testing.T, dest string) *store.Notification {
		n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), dest, "digest-1")
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Happy path: verified, idempotent key carried.
	n := mkNotif(t, fe.TLSServer().URL+"/hook")
	out, err := sender.Send(ctx, tn, n)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != "delivered" {
		t.Fatalf("send: %+v", out)
	}
	got := fe.Deliveries()
	if len(got) != 1 || !got[0].Verified || got[0].Key != n.ID {
		t.Fatalf("deliveries: %+v", got)
	}
	if got[0].Envelope.Version != WebhookBodyVersion || got[0].Envelope.Tenant != tn {
		t.Fatalf("envelope: %+v", got[0].Envelope)
	}
	// Signing key never travels: job args + envelope carry none.
	if strings.Contains(fmt.Sprintf("%+v", got[0]), "test-hmac-key") {
		t.Fatal("signing key leaked into delivery record")
	}
	// 500-class retries (error), 4xx fails terminally.
	fe.Behavior = []EndpointBehavior{{Status: http.StatusBadGateway}, {Status: http.StatusUnprocessableEntity}}
	if _, err := sender.Send(ctx, tn, mkNotif(t, fe.TLSServer().URL)); err == nil {
		t.Fatal("502 accepted")
	}
	out, err = sender.Send(ctx, tn, mkNotif(t, fe.TLSServer().URL))
	if err != nil || out.Status != "failed" {
		t.Fatalf("422: %+v %v", out, err)
	}
	// Oversize response refused.
	fe.Oversize = true
	out, err = sender.Send(ctx, tn, mkNotif(t, fe.TLSServer().URL))
	fe.Oversize = false
	if err != nil || out.Status != "failed" {
		t.Fatalf("oversize: %+v %v", out, err)
	}
}

func TestWebhookGatesDestinations(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: []byte("k"), Timeout: time.Second}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	for _, dest := range []string{
		"http://evil.example.com/hook",    // not allowlisted
		"http://127.0.0.1.evil.com/",      // suffix game
		"ftp://127.0.0.1/x",               // scheme
		"http://user:pass@127.0.0.1/",     // userinfo
		"http://[::1]/",                   // v6 loopback not listed
		"://missing-scheme",               // unparseable
		"https://127.0.0.1:1/unreachable", // refused conn is *transport* error, not fail — see below
	} {
		n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), dest, "d")
		if err != nil {
			t.Fatal(err)
		}
		out, err := sender.Send(ctx, tn, n)
		if dest == "https://127.0.0.1:1/unreachable" {
			if err == nil {
				t.Fatalf("%s: expected transport error", dest)
			}
			continue
		}
		if err != nil || out.Status != "failed" {
			t.Fatalf("%s: %+v %v (must fail closed)", dest, out, err)
		}
	}
}

func TestWebhookTimeoutIsUnknown(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	key := []byte("k")
	fe := NewFakeEndpoint(t, key)
	fe.Hang = 5 * time.Second
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: key, Roots: fe.Roots, Timeout: 200 * time.Millisecond}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), fe.TLSServer().URL, "d")
	if err != nil {
		t.Fatal(err)
	}
	out, err := sender.Send(ctx, tn, n)
	if err != nil {
		t.Fatalf("timeout must map to UNKNOWN, got error: %v", err)
	}
	if out.Status != "unknown" {
		t.Fatalf("timeout: %+v (must be unknown, never blind retry)", out)
	}
}

// TestWebhookHTTPSOnly: unencrypted HTTP is refused even for an
// allowlisted host (R3). TLS verification cannot protect a plaintext
// request, so the scheme gate — not the transport — enforces it.
func TestWebhookHTTPSOnly(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: []byte("k"), Timeout: time.Second}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), "http://127.0.0.1:9/hook", "d")
	if err != nil {
		t.Fatal(err)
	}
	out, err := sender.Send(ctx, tn, n)
	if err != nil {
		t.Fatalf("http dest must fail closed, got transport error: %v", err)
	}
	if out.Status != "failed" || !strings.Contains(out.ProviderRef, "scheme") {
		t.Fatalf("http dest: %+v (must refuse on scheme)", out)
	}
}

// TestWebhookKeyDedup proves the receiver side of the webhook
// idempotency contract (R4): same-key redelivery is acknowledged but
// applied exactly once. Transmission of X-Distance-Key is not the
// proof — genuine receiver dedup is.
func TestWebhookKeyDedup(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	key := []byte("test-hmac-key-32-bytes-long!!!!")
	fe := NewFakeEndpoint(t, key)
	sender := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: key, Roots: fe.Roots, Timeout: 5 * time.Second}
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), fe.TLSServer().URL+"/hook", "d")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		out, err := sender.Send(ctx, tn, n)
		if err != nil || out.Status != "delivered" {
			t.Fatalf("send %d: %+v %v", i, out, err)
		}
	}
	got := fe.Deliveries()
	if len(got) != 2 {
		t.Fatalf("deliveries: %d (both must arrive)", len(got))
	}
	applied := 0
	for _, d := range got {
		if !d.Verified {
			t.Fatal("delivery failed verification")
		}
		if !d.Duplicate {
			applied++
		}
	}
	if applied != 1 {
		t.Fatalf("applied %d times (want exactly once)", applied)
	}
}

func TestWebhookTLSVerified(t *testing.T) {
	p := testPool(t)
	s := store.New(p)
	ctx, cancel := ctxTest()
	defer cancel()
	fe := NewFakeEndpoint(t, []byte("k"))
	// Wrong roots: TLS verification must fail (proves we verify).
	bad := &WebhookSender{Store: s, AllowedHosts: []string{"127.0.0.1"},
		SigningKey: []byte("k"), Roots: nil, Timeout: 5 * time.Second}
	_ = bad
	tn := mk(t, "tn")
	if _, err := s.CreateTenant(ctx, tn, "t"); err != nil {
		t.Fatal(err)
	}
	// Host roots do not trust the fake CA: transport error expected.
	// (Whether it surfaces as UNKNOWN-timeout or conn error depends on
	// the handshake path; either way delivery must NOT succeed.)
	n, err := s.CreateNotification(ctx, tn, mk(t, "nf"), fe.TLSServer().URL, "d")
	if err != nil {
		t.Fatal(err)
	}
	out, err := bad.Send(ctx, tn, n)
	if err == nil && out.Status == "delivered" {
		t.Fatal("delivered with untrusted roots (TLS not verified)")
	}
}
