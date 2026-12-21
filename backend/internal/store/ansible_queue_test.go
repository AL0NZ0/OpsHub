package store

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestPostgresAnsibleLeaseQueue(t *testing.T) {
	url := os.Getenv("OPSHUB_TEST_DB_URL")
	if url == "" {
		t.Skip("use tests/postgres.sh")
	}
	ctx := t.Context()
	db, err := Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	type result struct {
		id  int64
		err error
	}
	submit := func(n int, unique bool) (ids map[int64]bool, rejected int) {
		t.Helper()
		ids = map[int64]bool{}
		results := make(chan result, n)
		for i := range n {
			go func() {
				name := "duplicate"
				if unique {
					name = fmt.Sprintf("worker-%d", i)
				}
				id, err := db.CreateJob(ctx, JobSpec{Check: true}, name)
				results <- result{id, err}
			}()
		}
		for range n {
			r := <-results
			if errors.Is(r.err, ErrQueueFull) {
				rejected++
			} else if r.err != nil {
				t.Error(r.err)
			} else {
				ids[r.id] = true
			}
		}
		return ids, rejected
	}
	dupes, rejected := submit(8, false)
	if len(dupes) != 1 || rejected != 0 {
		t.Fatalf("concurrent duplicates: %v, rejected %d", dupes, rejected)
	}
	ids, rejected := submit(maxQueuedJobs+2, true)
	if len(ids) != maxQueuedJobs-1 || rejected != 3 {
		t.Fatalf("admitted %d distinct jobs, rejected %d", len(ids), rejected)
	}
	duplicate, err := db.EnqueueJob(ctx, JobSpec{Check: true}, "duplicate")
	id := duplicate.ID
	if err != nil || !duplicate.Reused || !dupes[id] {
		t.Fatalf("duplicate while full: %+v %v", duplicate, err)
	}
	for i := range ids {
		if ok, err := db.CancelJob(ctx, i); !ok || err != nil {
			t.Fatalf("cancel queued: %v %v", ok, err)
		}
	}
	j, ok, err := db.ClaimJob(ctx, "owner")
	if err != nil || !ok || j.ID != id {
		t.Fatalf("claim: %v %v", ok, err)
	}
	if ok, err := db.CancelJob(ctx, id); err != nil || !ok {
		t.Fatalf("cancel running: %v %v", ok, err)
	}
	page, err := db.Jobs(ctx, "running", "", 1)
	if err != nil || len(page.Items) != 1 || !page.Items[0].CancelRequested {
		t.Fatalf("cancel request missing from list: %v", err)
	}
	if j, err := db.Job(ctx, id); err != nil || !j.CancelRequested {
		t.Fatalf("cancel request missing from details: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, "UPDATE ansible_jobs SET lease_until=$2 WHERE id=$1", id, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.UpdateJobProgress(ctx, id, "owner", Report{}); err == nil {
		t.Fatal("progress renewed expired lease")
	}
	if alive, _, err := db.HeartbeatJob(ctx, id, "owner"); err != nil || alive {
		t.Fatalf("heartbeat renewed expired lease: %v", err)
	}
	if err := db.FinishJob(ctx, id, "owner", "success", Report{}); err == nil {
		t.Fatal("late result accepted")
	}
	if n, err := db.RecoverStaleJobs(ctx); err != nil || n != 1 {
		t.Fatalf("recovered %d jobs: %v", n, err)
	}
	if j, err := db.Job(ctx, id); err != nil || j.CancelRequested || j.State != "failed" {
		t.Fatalf("stale cancellation after recovery: %v", err)
	}
	rerun, err := db.EnqueueJob(ctx, JobSpec{Check: true}, "duplicate")
	if err != nil || rerun.Reused || rerun.ID == id {
		t.Fatalf("could not rerun finished job: %v", err)
	}
	if ok, err := db.CancelJob(ctx, rerun.ID); !ok || err != nil {
		t.Fatalf("cleanup: %v %v", ok, err)
	}
}
