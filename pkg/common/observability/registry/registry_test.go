package registry

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

func newTestDelegating() *delegating {
	r := prometheus.NewRegistry()
	return &delegating{local: r, gather: r}
}

func newCounter(name string) prometheus.Counter {
	return prometheus.NewCounter(prometheus.CounterOpts{Name: name, Help: "h"})
}

func names(t *testing.T, g prometheus.Gatherer) map[string]bool {
	t.Helper()
	fams, err := g.Gather()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, f := range fams {
		out[f.GetName()] = true
	}
	return out
}

// Collectors registered before Redirect appear on the target afterwards, later ones register on
// it directly, and Gather reads the target.
func TestRedirectMovesEarlierCollectorsAndForwardsLaterOnes(t *testing.T) {
	d := newTestDelegating()
	before, after := newCounter("before_total"), newCounter("after_total")
	if err := d.Register(before); err != nil {
		t.Fatal(err)
	}
	if got := names(t, d); !got["before_total"] {
		t.Fatalf("before Redirect, Gather = %v", got)
	}
	target := prometheus.NewRegistry()
	old := Registry
	Registry = d
	defer func() { Registry = old }()
	Redirect(target)
	if err := d.Register(after); err != nil {
		t.Fatal(err)
	}
	got := names(t, target)
	if !got["before_total"] || !got["after_total"] {
		t.Fatalf("target holds %v, want both counters", got)
	}
	if g := names(t, d); !g["before_total"] || !g["after_total"] {
		t.Fatalf("Gather through the delegate = %v, want the target's", g)
	}
	if !d.Unregister(after) || names(t, target)["after_total"] {
		t.Fatal("Unregister did not reach the target")
	}
}

func TestDuplicateRegistrationIsRefused(t *testing.T) {
	d := newTestDelegating()
	c := newCounter("dup_total")
	if err := d.Register(c); err != nil {
		t.Fatal(err)
	}
	if err := d.Register(c); err == nil {
		t.Fatal("registering a collector twice must fail, as on any Prometheus registry")
	}
}
