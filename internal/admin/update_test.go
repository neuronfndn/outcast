package admin

import (
	"testing"
	"time"

	"github.com/neuronfndn/outcast/internal/update"
)

func TestInstallNow(t *testing.T) {
	night := time.Date(2026, 12, 23, 3, 30, 0, 0, time.Local)
	rel := &update.Release{Version: "0.2.0", Date: night.Add(-25 * time.Hour)}
	good := Updates{Latest: rel, Helper: true}
	if !installNow(good, night) {
		t.Fatal("does not install a good update at night")
	}
	last := func(state, to string) Updates {
		u := good
		u.Last = &update.Status{State: state, To: to}
		return u
	}
	for name, c := range map[string]struct {
		u    Updates
		now  time.Time
		want bool
	}{
		"by day": {good, night.Add(9 * time.Hour), false}, "none": {Updates{Helper: true}, night, false}, "no helper": {Updates{Latest: rel}, night, false},
		"too new": {Updates{Latest: &update.Release{Date: night.Add(-23 * time.Hour)}, Helper: true}, night, false}, "busy": {Updates{Latest: rel, Helper: true, Busy: true}, night, false},
		"it failed before": {last(update.Failed, "0.2.0"), night, false}, "it was cut off before": {last(update.Working, "0.2.0"), night, false},
		"another one failed": {last(update.Failed, "0.1.9"), night, true}, "the one before worked": {last(update.Done, "0.1.9"), night, true},
	} {
		if got := installNow(c.u, c.now); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
