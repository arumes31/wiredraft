package store

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"wiredraft/internal/model"
)

// testPostgresStore runs a test against a fresh, migrated database created
// next to WIREDRAFT_TEST_DATABASE_URL (whose role must be allowed to create
// databases). Without that variable the test is skipped, so plain `go test`
// keeps working offline; CI sets it.
func testPostgresStore(t *testing.T) (*PostgresStore, *pgxpool.Pool) {
	t.Helper()
	adminURL := os.Getenv("WIREDRAFT_TEST_DATABASE_URL")
	if adminURL == "" {
		t.Skip("WIREDRAFT_TEST_DATABASE_URL is not set")
	}
	ctx := t.Context()
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("connecting to test server: %v", err)
	}
	t.Cleanup(func() { _ = admin.Close(context.Background()) })
	name := fmt.Sprintf("wiredraft_test_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("creating test database: %v", err)
	}
	t.Cleanup(func() {
		_, _ = admin.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	})
	parsed, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("parsing test database url: %v", err)
	}
	parsed.Path = "/" + name
	pool, err := OpenDatabase(ctx, parsed.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := MigrateDatabase(pool); err != nil {
		t.Fatalf("migrating test database: %v", err)
	}
	topologies := NewPostgresStore(pool)
	if err := topologies.EnsureOrganizations(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := topologies.EnsureDemo(ctx); err != nil {
		t.Fatal(err)
	}
	return topologies, pool
}

func firstTopology(t *testing.T, topologies *PostgresStore) model.Topology {
	t.Helper()
	summaries, err := topologies.List(t.Context())
	if err != nil || len(summaries) == 0 {
		t.Fatalf("listing topologies = %v, %v", summaries, err)
	}
	topology, err := topologies.Get(t.Context(), summaries[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	return topology
}

func TestPostgresMutateRejectsStaleRevision(t *testing.T) {
	topologies, _ := testPostgresStore(t)
	topology := firstTopology(t, topologies)
	rename := func(name string) func(*model.Topology) error {
		return func(current *model.Topology) error { current.Name = name; return nil }
	}
	updated, err := topologies.MutateAtRevision(t.Context(), topology.ID, topology.Revision, rename("first"))
	if err != nil || updated.Revision != topology.Revision+1 {
		t.Fatalf("first save = revision %d, %v", updated.Revision, err)
	}
	_, err = topologies.MutateAtRevision(t.Context(), topology.ID, topology.Revision, rename("stale"))
	var conflict *RevisionConflictError
	if !errors.As(err, &conflict) || conflict.Actual != updated.Revision {
		t.Fatalf("stale save error = %v, want revision conflict at %d", err, updated.Revision)
	}
	if err := topologies.DeleteAtRevision(t.Context(), topology.ID, topology.Revision, nil); !errors.As(err, &conflict) {
		t.Fatalf("stale delete error = %v, want revision conflict", err)
	}
	stored, err := topologies.Get(t.Context(), topology.ID)
	if err != nil || stored.Name != "first" {
		t.Fatalf("stored name = %q, %v; a stale write leaked through", stored.Name, err)
	}
}

func TestPostgresConcurrentSavesAtOneRevisionCommitOnce(t *testing.T) {
	topologies, _ := testPostgresStore(t)
	topology := firstTopology(t, topologies)
	const writers = 8
	var wait sync.WaitGroup
	errs := make([]error, writers)
	for index := range writers {
		wait.Go(func() {
			_, errs[index] = topologies.MutateAtRevision(t.Context(), topology.ID, topology.Revision, func(current *model.Topology) error {
				current.Name = fmt.Sprintf("writer %d", index)
				return nil
			})
		})
	}
	wait.Wait()
	succeeded := 0
	for _, err := range errs {
		var conflict *RevisionConflictError
		switch {
		case err == nil:
			succeeded++
		case !errors.As(err, &conflict):
			t.Fatalf("concurrent save error = %v, want nil or revision conflict", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("%d of %d saves at one revision committed, want exactly 1", succeeded, writers)
	}
}

func TestPostgresInstanceLockIsExclusive(t *testing.T) {
	_, pool := testPostgresStore(t)
	release, lost, err := AcquireInstanceLock(t.Context(), pool)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AcquireInstanceLock(t.Context(), pool); !errors.Is(err, ErrInstanceRunning) {
		t.Fatalf("second lock error = %v, want ErrInstanceRunning", err)
	}
	select {
	case err := <-lost:
		t.Fatalf("healthy lock reported lost: %v", err)
	default:
	}
	release()
	release() // idempotent
	again, _, err := AcquireInstanceLock(t.Context(), pool)
	if err != nil {
		t.Fatalf("lock after release error = %v", err)
	}
	again()
}

func TestPostgresPhotoReferencesReadsEveryDocument(t *testing.T) {
	topologies, _ := testPostgresStore(t)
	topology := firstTopology(t, topologies)
	references, err := topologies.PhotoReferences(t.Context())
	if err != nil || len(references) != 0 {
		t.Fatalf("references without photos = %v, %v", references, err)
	}
	photoID, err := model.NewID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := topologies.Mutate(t.Context(), topology.ID, func(current *model.Topology) error {
		current.Photos = append(current.Photos, model.Photo{
			ID: photoID, TargetKind: model.PhotoTargetTopology, TargetID: current.ID,
			OriginalName: "rack.png", MediaType: "image/png", SizeBytes: 1, CreatedAt: time.Now().UTC(),
		})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	references, err = topologies.PhotoReferences(t.Context())
	want := PhotoReference{TopologyID: topology.ID, PhotoID: photoID, MediaType: "image/png"}
	if err != nil || len(references) != 1 || references[0] != want {
		t.Fatalf("references = %v, %v; want [%v]", references, err, want)
	}
}
