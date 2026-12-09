package db

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"
)

// testDSN returns the test database URL or skips (hermetic-compatible:
// DB legs run only when the caller provides a database).
func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("DISTANCE_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("DISTANCE_TEST_DATABASE_URL unset (DB leg runs under test-db.sh)")
	}
	return dsn
}

func ctxTest() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 2*time.Minute)
}

func TestMigrateFreshAndIdempotent(t *testing.T) {
	dsn := testDSN(t)
	ctx, cancel := ctxTest()
	defer cancel()
	v1, err := Migrate(ctx, dsn)
	if err != nil {
		t.Fatalf("fresh migrate: %v", err)
	}
	latest, err := LatestAvailable()
	if err != nil {
		t.Fatal(err)
	}
	if v1 != latest {
		t.Fatalf("applied=%d latest=%d", v1, latest)
	}
	v2, err := Migrate(ctx, dsn)
	if err != nil {
		t.Fatalf("re-migrate: %v", err)
	}
	if v2 != v1 {
		t.Fatalf("re-migrate moved version %d -> %d", v1, v2)
	}
	applied, riverOK, pgMajor, err := Status(ctx, dsn)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if applied != latest || !riverOK || pgMajor != "18" {
		t.Fatalf("status: applied=%d river=%v pg=%s", applied, riverOK, pgMajor)
	}
}

func TestMigrateConcurrentBoot(t *testing.T) {
	dsn := testDSN(t)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := ctxTest()
			defer cancel()
			_, err := Migrate(ctx, dsn)
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent migrate: %v", err)
		}
	}
}

func TestLatestAvailableFailsClosed(t *testing.T) {
	v, err := LatestAvailable()
	if err != nil {
		t.Fatal(err)
	}
	if v != 12 {
		t.Fatalf("latest=%d, want 12 (tenancy + users + P3 A-12 set + seed ledger)", v)
	}
}
