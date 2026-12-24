package runs

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/boarding-party/boardingparty/internal/store"
)

// costRun stores an AI run that has spent usd so far, still running or not.
func costRun(t *testing.T, svc *Service, id string, usd float64, running bool, started time.Time) {
	t.Helper()
	if err := svc.Store.CreateRun(store.Run{ID: id, Token: id, Persona: "ann", Role: "buyer", Story: "checkout",
		State: store.RunRunning, Started: started}); err != nil {
		t.Fatal(err)
	}
	// Opus output is $20 per million tokens.
	u := Usage{ByModel: map[string]Counts{"claude-opus-5-5": {Output: uint64(usd * 50_000)}}}
	if err := svc.SaveUsage(id, u, time.Now()); err != nil {
		t.Fatal(err)
	}
	if !running {
		if _, err := svc.Store.FinishRun(id, store.RunDone, "ok", started.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestGateReservesRunsUnderWay(t *testing.T) {
	svc, _ := newSvc(t) // budget $5
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	// Yesterday's finished runs say a run costs about $1.
	costRun(t, svc, "y1", 1, false, now.Add(-30*time.Hour))
	costRun(t, svc, "y2", 1, false, now.Add(-29*time.Hour))
	for _, id := range []string{"a", "b", "c"} {
		costRun(t, svc, id, 0.10, true, now.Add(-time.Minute))
	}
	// $0.30 spent, plus $0.90 still expected from each of three: $3.00,
	// and one more run of about $1 fits in $5.
	if err := svc.Gate(now); err != nil {
		t.Fatalf("three under way: %v", err)
	}
	costRun(t, svc, "d", 0.10, true, now.Add(-time.Minute))
	costRun(t, svc, "e", 0.10, true, now.Add(-time.Minute))
	// $0.50 spent plus $4.50 expected: the budget is taken.
	err := svc.Gate(now)
	if !errors.Is(err, ErrOverBudget) || !strings.Contains(err.Error(), "under way") {
		t.Fatalf("five under way: %v", err)
	}
}

func TestGateStopsRunThatWouldOverspend(t *testing.T) {
	svc, _ := newSvc(t) // budget $5
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	costRun(t, svc, "y1", 2, false, now.Add(-30*time.Hour))
	costRun(t, svc, "t1", 3.5, false, now.Add(-time.Hour))
	// $3.50 spent today and a run costs about $2: the next one would end
	// near $5.50, so it waits.
	if err := svc.Gate(now); !errors.Is(err, ErrOverBudget) {
		t.Fatalf("got %v", err)
	}
}

func TestGateAllowsFirstRunOfTheDay(t *testing.T) {
	svc, _ := newSvc(t) // budget $5
	now := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	// Runs have been dear, dearer than the whole budget; the first run of
	// the day still starts, or nothing ever would.
	costRun(t, svc, "y1", 7, false, now.Add(-30*time.Hour))
	if err := svc.Gate(now); err != nil {
		t.Fatal(err)
	}
}
